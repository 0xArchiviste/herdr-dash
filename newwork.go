package main

// New work resets a thread's progress. A thread that reported "100% Done"
// (or any percent) and then gets more to do shows "in progress, no estimate
// yet" with the new task's start time until its agent reports again; the
// previous run's final percent goes to the timeline only.
//
// New work is any of:
//   - a follow-up in threads/<id>.task.md: herdr-projects appends one, with
//     its time, for every `thread prompt` (the coordinator, a routine, a
//     prompt or Next line sent from Dash);
//   - a prompt or Next line Dash itself sent (marked at once, before the
//     next thread list);
//   - the pane's agent going from idle or done back to working after resting
//     there for at least Config.NewWorkAfter (the user typed in the pane);
//     shorter rests are status noise inside one turn and do not count;
//   - the agent's own progress record: a prompt submitted after a "Done"
//     report (the reporter hook stamps reminded_at on every prompt, and on
//     nothing else once the record says 100).
//
// A signal counts only when it is newer than the agent's last report, so an
// old follow-up the agent already took in changes nothing, and the next
// report (reported_at at or after the new start) ends the reset. Each
// signal acts once: the reset never comes back for the same signal.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// progressRec is a pane's self-report, <root>/.progress/<pane>-<hash>.json
// (internal/projects.ProgressRecord, read here without the socket hash).
type progressRec struct {
	PaneID     string `json:"pane_id"`
	TerminalID string `json:"terminal_id"`
	Activity   string `json:"activity"`
	Percent    *int   `json:"percent"`
	ReportedAt int64  `json:"reported_at"`
	RemindedAt int64  `json:"reminded_at"`
	Started    int64  `json:"session_started_at"`
}

type fileStamp struct {
	mod  time.Time
	size int64
}

type progressHit struct {
	stamp fileStamp
	rec   *progressRec
}

type followUpHit struct {
	stamp fileStamp
	at    time.Time
}

// runState is one thread's current run as Dash sees it.
type runState struct {
	start        time.Time // the newest new-work signal acted on
	active       bool      // no report since start: progress is reset
	prevPercent  int
	prevActivity string
	basePercent  int // what the thread list showed at the reset, for
	baseActivity string
}

type paneRest struct {
	status string
	since  time.Time // zero: already so when Dash first saw the pane
}

// newWorkState is the collector's part; guarded by c.mu.
type newWorkState struct {
	runs      map[string]*runState   // thread key
	rest      map[string]paneRest    // pane id
	workAt    map[string]time.Time   // pane id -> back to work after a rest
	sent      map[string]time.Time   // thread key -> Dash sent it work
	progress  map[string]progressHit // record path
	followUps map[string]followUpHit // task file path
}

func (c *Collector) newWorkAfter() time.Duration {
	if c.cfg.NewWorkAfter > 0 {
		return c.cfg.NewWorkAfter
	}
	return max(3*c.cfg.Poll, 10*time.Second)
}

// notePanes follows each pane's agent status between two pane lists.
// Called with c.mu held.
func (c *Collector) notePanes(panes []Pane, first bool, now time.Time) {
	nw := &c.nw
	if nw.rest == nil {
		nw.rest, nw.workAt = map[string]paneRest{}, map[string]time.Time{}
	}
	seen := make(map[string]bool, len(panes))
	for _, p := range panes {
		seen[p.PaneID] = true
		prev, known := nw.rest[p.PaneID]
		if known && prev.status == p.AgentStatus {
			continue
		}
		if known && p.AgentStatus == "working" && (prev.status == "idle" || prev.status == "done") &&
			(prev.since.IsZero() || now.Sub(prev.since) >= c.newWorkAfter()) {
			nw.workAt[p.PaneID] = now
		}
		since := now
		if !known && first {
			since = time.Time{}
		}
		nw.rest[p.PaneID] = paneRest{status: p.AgentStatus, since: since}
	}
	for id := range nw.rest {
		if !seen[id] {
			delete(nw.rest, id)
			delete(nw.workAt, id)
		}
	}
}

// markSent notes that Dash gave a thread new work. Takes c.mu.
func (c *Collector) markSent(key string) {
	c.mu.Lock()
	if c.nw.sent == nil {
		c.nw.sent = map[string]time.Time{}
	}
	c.nw.sent[key] = time.Now().Truncate(time.Second)
	c.mu.Unlock()
}

func stampOf(path string) (fileStamp, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return fileStamp{}, false
	}
	return fileStamp{fi.ModTime(), fi.Size()}, true
}

// lastFollowUp is the time of the newest `### <time>` heading under the
// task file's `## Follow-ups`. Called with c.mu held; files are read again
// only when they change.
func (c *Collector) lastFollowUp(path string) time.Time {
	st, ok := stampOf(path)
	if !ok {
		delete(c.nw.followUps, path)
		return time.Time{}
	}
	if c.nw.followUps == nil {
		c.nw.followUps = map[string]followUpHit{}
	}
	if h, ok := c.nw.followUps[path]; ok && h.stamp == st {
		return h.at
	}
	h := followUpHit{stamp: st}
	if f, err := os.Open(path); err == nil {
		inside := false
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "## ") {
				inside = strings.TrimSpace(line) == "## Follow-ups"
				continue
			}
			if v, ok := strings.CutPrefix(line, "### "); ok && inside {
				if t := parseTime(strings.TrimSpace(v)); t.After(h.at) {
					h.at = t
				}
			}
		}
		f.Close()
	}
	c.nw.followUps[path] = h
	return h.at
}

// paneProgress is the pane's progress record: the one for this pane id
// whose terminal is the pane's (when both know one), newest first.
// Called with c.mu held.
func (c *Collector) paneProgress(pane Pane) *progressRec {
	if pane.PaneID == "" {
		return nil
	}
	dir := filepath.Join(c.cfg.Root, ".progress")
	paths, _ := filepath.Glob(filepath.Join(dir, strings.ReplaceAll(pane.PaneID, ":", "_")+"-*.json"))
	if c.nw.progress == nil {
		c.nw.progress = map[string]progressHit{}
	}
	var best *progressRec
	for _, path := range paths {
		st, ok := stampOf(path)
		if !ok {
			continue
		}
		h, ok := c.nw.progress[path]
		if !ok || h.stamp != st {
			h = progressHit{stamp: st}
			if b, err := os.ReadFile(path); err == nil {
				var r progressRec
				if json.Unmarshal(b, &r) == nil {
					h.rec = &r
				}
			}
			c.nw.progress[path] = h
		}
		r := h.rec
		if r == nil || r.PaneID != pane.PaneID || (r.TerminalID != "" && pane.TerminalID != "" && r.TerminalID != pane.TerminalID) {
			continue
		}
		if best == nil || max(r.ReportedAt, r.Started) > max(best.ReportedAt, best.Started) {
			best = r
		}
	}
	return best
}

// forgetProgress drops cached records whose files are gone. Called with
// c.mu held, once a refresh.
func (c *Collector) forgetProgress() {
	for path := range c.nw.progress {
		if _, ok := stampOf(path); !ok {
			delete(c.nw.progress, path)
		}
	}
}

// runOf decides what a live, open thread's progress shows: the agent's
// newest report, or the reset after new work. th already holds the thread
// list's values. Called with c.mu held from rebuild.
func (c *Collector) runOf(slug string, t RawThread, pane Pane, th *Thread, now time.Time) {
	nw := &c.nw
	if nw.runs == nil {
		nw.runs = map[string]*runState{}
	}
	key := slug + "/" + t.ID
	rec := c.paneProgress(pane)
	// The record is what the thread list copies, sooner.
	if rec != nil && rec.ReportedAt > 0 {
		th.Activity, th.Percent = rec.Activity, 0
		if rec.Percent != nil {
			th.Percent = *rec.Percent
		}
	}
	var signal time.Time
	later := func(v time.Time) {
		if v.After(signal) {
			signal = v
		}
	}
	later(c.lastFollowUp(filepath.Join(c.cfg.Root, slug, "threads", t.ID+".task.md")))
	later(nw.sent[key])
	later(nw.workAt[pane.PaneID])
	if rec != nil && rec.ReportedAt > 0 && rec.Percent != nil && *rec.Percent == 100 && rec.RemindedAt > rec.ReportedAt {
		later(time.Unix(rec.RemindedAt, 0))
	}
	r := nw.runs[key]
	if r == nil {
		r = &runState{}
		nw.runs[key] = r
	}
	reported := int64(0)
	if rec != nil {
		reported = rec.ReportedAt
	}
	if signal.After(r.start) {
		if signal.Unix() > reported && (th.Percent != 0 || th.Activity != "" || r.active) {
			if !r.active {
				r.prevPercent, r.prevActivity = th.Percent, th.Activity
				c.noteNewWork(key, slug, signal, r.prevPercent, r.prevActivity)
			}
			r.active, r.basePercent, r.baseActivity = true, th.Percent, th.Activity
		}
		r.start = signal
	}
	if r.active {
		switch {
		case rec != nil && rec.ReportedAt >= r.start.Unix():
			r.active = false
		case rec == nil && (th.Percent != r.basePercent || th.Activity != r.baseActivity):
			r.active = false // no record to read: the thread list moved on
		}
	}
	if !r.active {
		return
	}
	th.Percent, th.Activity = 0, ""
	th.RunStarted = r.start.UTC().Format(time.RFC3339)
	th.PrevPercent, th.PrevActivity = r.prevPercent, r.prevActivity
	if last := parseTime(th.LastActivity); r.start.After(last) {
		th.LastActivity = th.RunStarted
	}
}

// noteNewWork puts the reset in the thread's timeline, with the previous
// run's final percent. Called with c.mu held.
func (c *Collector) noteNewWork(key, slug string, at time.Time, pct int, act string) {
	text := "Previous run: no progress reported"
	if pct > 0 || act != "" {
		text = "Previous run ended at " + fmt.Sprintf("%d%%", pct)
		if act != "" && !(pct == 100 && act == "Done") {
			text += " · " + act
		} else if pct == 100 {
			text += " · Done"
		}
	}
	if c.progress == nil {
		c.progress = map[string][]TLEvent{}
	}
	l := append(c.progress[key], TLEvent{At: at.UTC().Format(time.RFC3339), Type: "newwork", Label: "New work", Text: text, Percent: pct})
	if len(l) > tlProgressCap {
		l = l[len(l)-tlProgressCap:]
	}
	c.progress[key] = l
	c.progressN[slug]++
}

// forgetRuns drops the state of threads no longer listed. Called with c.mu
// held.
func (c *Collector) forgetRuns(keep map[string]bool) {
	for k := range c.nw.runs {
		if !keep[k] {
			delete(c.nw.runs, k)
			delete(c.nw.sent, k)
		}
	}
	for k := range c.nw.sent {
		if !keep[k] {
			delete(c.nw.sent, k)
		}
	}
}
