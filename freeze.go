package main

// Frozen projects: paused in herdr-projects, their coordinator and thread
// panes closed to free memory, and kept off across restarts.
//
// A freeze is a tier-2 bulk action of the Master window (internal/fleet:
// preview, typed count, audit). For each project it
//   1. writes a checkpoint of what ran: every thread's id, profile, pane and
//      native session id (the agent_session herdr reports, as Memory Guard
//      records it), and the coordinator's;
//   2. pauses the project (`herdr-projects pause`): the ticker then skips
//      it entirely (no open, nudge, routine, auto-resolve or launch);
//   3. closes its thread, leftover and coordinator panes (`herdr pane
//      close`). A pane herdr will not close without a confirmation (the
//      last pane of a worktree group) is left open and reported, never
//      forced, the way leftover.go does it;
//   4. records the project in Dash's state file (frozen.json).
// Closed panes are gone from herdr's session, so herdr does not restore
// them on its next start. On Dash's start, and on every snapshot, a frozen
// project with live panes is flagged (Attention, GET /api/frozen).
//
// Unfreeze resumes the project and reopens its coordinator (`herdr-projects
// open`, which resumes the coordinator's recorded session). With "threads"
// it also brings back the checkpoint's threads that are still open: a
// native resume (`claude --resume`, `codex resume`) in a new pane where the
// session id is known, else `herdr-projects thread restart`.
//
//   GET /api/frozen   the frozen set, live-pane warnings, the RAM freed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xArchiviste/herdr-dash/internal/fleet"
)

// FrozenEntry is one frozen project in frozen.json.
type FrozenEntry struct {
	FrozenAt     string   `json:"frozen_at"`
	By           string   `json:"by"`
	Batch        string   `json:"batch,omitempty"`
	Checkpoint   string   `json:"checkpoint,omitempty"` // its file; "" when frozen by hand
	StatusBefore string   `json:"status_before,omitempty"`
	FreedRSS     uint64   `json:"freed_rss,omitempty"` // RSS of the panes it closed, at the time
	PanesClosed  int      `json:"panes_closed,omitempty"`
	LeftOpen     []string `json:"left_open,omitempty"`
	Note         string   `json:"note,omitempty"`
}

type frozenFileV1 struct {
	Version  int                    `json:"version"`
	Projects map[string]FrozenEntry `json:"projects"`
}

// FrozenStore is frozen.json: read once at start, rewritten atomically on
// each change. Path "off" (or "") keeps it in memory only.
type FrozenStore struct {
	path string
	mu   sync.Mutex
	m    map[string]FrozenEntry
	err  string
}

// FrozenPath is $XDG_CONFIG_HOME/herdr-dash/frozen.json.
func FrozenPath(getenv func(string) string, home string) string {
	base := getenv("XDG_CONFIG_HOME")
	if base == "" || !filepath.IsAbs(base) {
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "herdr-dash", "frozen.json")
}

func NewFrozenStore(path string) *FrozenStore {
	s := &FrozenStore{path: path, m: map[string]FrozenEntry{}}
	if !s.persistent() {
		return s
	}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		s.err = err.Error()
	default:
		var f frozenFileV1
		if err := json.Unmarshal(b, &f); err != nil {
			s.err = "frozen.json: " + err.Error()
		} else if f.Version != 1 {
			s.err = fmt.Sprintf("frozen.json: version %d is not supported", f.Version)
		} else {
			for k, v := range f.Projects {
				s.m[k] = v
			}
		}
	}
	if s.err != "" {
		log.Printf("frozen projects: %s", s.err)
	}
	return s
}

func (s *FrozenStore) persistent() bool { return s.path != "" && s.path != "off" }

// checkpointDir is where checkpoints go ("" when the store is in memory).
func (s *FrozenStore) checkpointDir() string {
	if !s.persistent() {
		return ""
	}
	return filepath.Join(filepath.Dir(s.path), "checkpoints")
}

func (s *FrozenStore) Get(slug string) (FrozenEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[slug]
	return e, ok
}

func (s *FrozenStore) All() map[string]FrozenEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]FrozenEntry, len(s.m))
	for k, v := range s.m {
		out[k] = v
	}
	return out
}

func (s *FrozenStore) Set(slug string, e FrozenEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[slug] = e
	return s.saveLocked()
}

func (s *FrozenStore) Delete(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, slug)
	return s.saveLocked()
}

func (s *FrozenStore) saveLocked() error {
	if !s.persistent() {
		return nil
	}
	b, err := json.MarshalIndent(frozenFileV1{Version: 1, Projects: s.m}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, append(b, '\n'))
}

// writeAtomic writes b to path through a temp file renamed over it (0600).
func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// registerFrozen is --freeze-register: record projects frozen by hand
// (paused, panes already closed) with no checkpoint; entries already there
// stay as they are.
func registerFrozen(path, list string, now time.Time) (string, error) {
	s := NewFrozenStore(path)
	if s.err != "" {
		return "", errors.New(s.err)
	}
	if !s.persistent() {
		return "", errors.New("--freeze-register needs a --frozen-state file")
	}
	var added, kept []string
	for _, slug := range strings.Split(list, ",") {
		slug = strings.TrimSpace(slug)
		if slug == "" {
			continue
		}
		if !slugRe.MatchString(slug) {
			return "", fmt.Errorf("bad project name %q", slug)
		}
		if _, ok := s.Get(slug); ok {
			kept = append(kept, slug)
			continue
		}
		s.m[slug] = FrozenEntry{FrozenAt: now.UTC().Format(time.RFC3339), By: "user", Note: "registered as frozen by hand (paused, panes closed before Dash tracked it; no checkpoint)"}
		added = append(added, slug)
	}
	s.mu.Lock()
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("%s: registered %d frozen project(s)", path, len(added))
	if len(added) > 0 {
		msg += ": " + strings.Join(added, ", ")
	}
	if len(kept) > 0 {
		msg += "; already registered: " + strings.Join(kept, ", ")
	}
	return msg, nil
}

// ---------------------------------------------------------------- panes

// FrozenMark is a frozen project in the snapshot.
type FrozenMark struct {
	Since      string `json:"since"`
	Live       int    `json:"live"` // live panes it has all the same
	Checkpoint bool   `json:"checkpoint"`
	FreedRSS   uint64 `json:"freed_rss,omitempty"`
}

// projPane is one live pane of a project: what a freeze closes and what
// its checkpoint records.
type projPane struct {
	fleet.FreezePane
	Title     string
	Profile   string
	AgentName string
	Tab       string
	Workspace string
	Cwd       string
	Session   string
	Status    string // herdr's agent_status
}

// projectPanes is every live pane of slug: its coordinators (the ticker's
// list and the record of `open`, each checked as coordinator() does), its
// open threads' panes and its leftovers. busy describes the agents a
// freeze would stop mid-work. c.mu must not be held.
func (c *Collector) projectPanes(slug string) (out []projPane, busy []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.projectPanesLocked(slug)
}

func (c *Collector) projectPanesLocked(slug string) (out []projPane, busy []string) {
	p := c.projects[slug]
	if p == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	rss := map[string]uint64{}
	if c.sys != nil {
		for _, pr := range c.sys.Frame().Procs {
			if pr.Pane != "" {
				rss[pr.Pane] += pr.RSS
			}
		}
	}
	add := func(pn Pane, kind string) *projPane {
		if seen[pn.PaneID] || pn.PaneID == "" {
			return nil
		}
		seen[pn.PaneID] = true
		out = append(out, projPane{FreezePane: fleet.FreezePane{Pane: pn.PaneID, Kind: kind, Agent: pn.Agent, RSS: rss[pn.PaneID]},
			Tab: pn.TabID, Workspace: pn.WorkspaceID, Cwd: strings.TrimSuffix(pn.Cwd, deletedSuffix), Session: pn.session(), Status: pn.AgentStatus})
		return &out[len(out)-1]
	}
	// Threads first (their states decide what is busy).
	for _, t := range p.threads {
		if t.Status == "resolved" || t.PaneID == "" {
			continue
		}
		pn, ok := c.panes[t.PaneID]
		if !ok {
			continue
		}
		pp := add(pn, "thread")
		if pp == nil {
			continue
		}
		state := dashState(t, pn.AgentStatus)
		if c.showsPrompt(pn) && c.prompts[pn.PaneID] != nil {
			state = "blocked"
		}
		pp.Thread, pp.State, pp.Title, pp.Profile, pp.AgentName = t.ID, state, t.Title, t.Profile, t.AgentName
		if pp.Agent == "" {
			pp.Agent = t.Agent
		}
		if pp.Profile == "" {
			pp.Profile = c.projectProfile(slug, "thread")
		}
		if launchOf(t, pn.AgentStatus != "") != nil {
			busy = append(busy, t.ID+" launching")
		} else if state == "working" || state == "blocked" {
			busy = append(busy, t.ID+" "+map[string]string{"working": "working", "blocked": "blocked on a prompt"}[state])
		}
	}
	if set := c.leftovers()[slug]; set != nil {
		ids := make([]string, 0, len(set.threads))
		for id := range set.threads {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			for _, l := range set.threads[id] {
				if pn, ok := c.panes[l.Pane]; ok {
					if pp := add(pn, "leftover"); pp != nil {
						pp.Thread = id
					}
				}
			}
		}
		for _, l := range set.orphans {
			if pn, ok := c.panes[l.Pane]; ok {
				add(pn, "leftover")
			}
		}
	}
	// Coordinators: the one Dash shows, then every other live one the
	// ticker or `open` recorded.
	co := c.coordinator(p)
	coordOK := func(pn Pane) bool {
		if proj, _ := pn.Tokens["hp_project"].(string); proj == slug {
			return true
		}
		return p.record.Cwd != "" && (pn.Cwd == p.record.Cwd || pn.ForegroundCwd == p.record.Cwd)
	}
	var coords []Pane
	if pn, ok := c.panes[co.PaneID]; ok && co.PaneID != "" {
		coords = append(coords, pn)
	}
	for _, lc := range p.coords {
		if pn, ok := c.panes[lc.PaneID]; ok && coordOK(pn) {
			coords = append(coords, pn)
		}
	}
	if pn, ok := c.panes[p.record.PaneID]; ok && p.record.PaneID != "" && coordOK(pn) {
		coords = append(coords, pn)
	}
	for _, pn := range coords {
		pp := add(pn, "coordinator")
		if pp == nil {
			continue
		}
		pp.Profile = p.record.Profile
		if pp.Profile == "" {
			pp.Profile = c.projectProfile(slug, "coordinator")
		}
		if pn.PaneID == co.PaneID {
			pp.State = co.State
			switch co.State {
			case "working":
				busy = append(busy, "coordinator working")
			case "blocked":
				busy = append(busy, "coordinator blocked on a prompt")
			}
		}
	}
	return out, busy
}

// frozenMarks sets Frozen on the snapshot's frozen projects, with the live
// panes each still has. c.mu is held.
func (c *Collector) frozenMarks(snap *Snapshot) {
	if c.frozen == nil {
		return
	}
	all := c.frozen.All()
	for i := range snap.Projects {
		e, ok := all[snap.Projects[i].Slug]
		if !ok {
			continue
		}
		ps, _ := c.projectPanesLocked(snap.Projects[i].Slug)
		snap.Projects[i].Frozen = &FrozenMark{Since: e.FrozenAt, Live: len(ps), Checkpoint: e.Checkpoint != "", FreedRSS: e.FreedRSS}
	}
}

// ---------------------------------------------------------------- checkpoint

type cpPane struct {
	Pane      string `json:"pane"`
	Tab       string `json:"tab,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Session   string `json:"session"` // native session id; "" when herdr reported none
	Cwd       string `json:"cwd,omitempty"`
	Profile   string `json:"profile,omitempty"`
	RSS       uint64 `json:"rss,omitempty"`
}

type cpThread struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	Profile   string `json:"profile"`
	AgentName string `json:"agent_name,omitempty"`
	Live      string `json:"live"`  // herdr's agent_status when frozen
	State     string `json:"state"` // Dash's state when frozen
	cpPane
}

type cpLeftover struct {
	Pane   string `json:"pane"`
	Thread string `json:"thread,omitempty"`
	Agent  string `json:"agent,omitempty"`
}

// Checkpoint is what ran in a project when it was frozen.
type Checkpoint struct {
	Version      int          `json:"version"`
	Slug         string       `json:"slug"`
	FrozenAt     string       `json:"frozen_at"`
	Batch        string       `json:"batch,omitempty"`
	StatusBefore string       `json:"status_before"`
	Coordinators []cpPane     `json:"coordinators"`
	Threads      []cpThread   `json:"threads"`
	Leftovers    []cpLeftover `json:"leftovers"`
	RSS          uint64       `json:"rss"`
}

func readCheckpoint(path string) (*Checkpoint, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cp Checkpoint
	if err := json.Unmarshal(b, &cp); err != nil {
		return nil, err
	}
	return &cp, nil
}

// ---------------------------------------------------------------- actions

// Freezer runs freeze and unfreeze steps for the fleet actuator.
type Freezer struct {
	a     *Actions
	store *FrozenStore
	now   func() time.Time
	// checkpoints kept in memory when the store has no file.
	mu  sync.Mutex
	mem map[string]*Checkpoint
}

func NewFreezer(a *Actions) *Freezer {
	return &Freezer{a: a, store: a.col.frozen, now: time.Now, mem: map[string]*Checkpoint{}}
}

// facts is what a freeze of slug would stop, for the plan.
func (fz *Freezer) facts(slug string) *fleet.FreezeFacts {
	fz.sample()
	ps, busy := fz.a.col.projectPanes(slug)
	f := &fleet.FreezeFacts{Busy: busy, Panes: []fleet.FreezePane{}}
	for _, p := range ps {
		f.Panes = append(f.Panes, p.FreezePane)
		f.RSS += p.RSS
	}
	return f
}

// sample refreshes the System strip's process frame when no page keeps it
// fresh: the memory a freeze frees comes from it.
func (fz *Freezer) sample() {
	if s := fz.a.col.sys; s != nil && s.Stale() {
		fz.a.col.SampleSystem()
	}
}

func (fz *Freezer) checkpointOf(slug string, e FrozenEntry) *Checkpoint {
	if e.Checkpoint == "" {
		return nil
	}
	fz.mu.Lock()
	cp := fz.mem[e.Checkpoint]
	fz.mu.Unlock()
	if cp != nil {
		return cp
	}
	cp, err := readCheckpoint(e.Checkpoint)
	if err != nil {
		log.Printf("frozen %s: checkpoint %s: %v", slug, e.Checkpoint, err)
		return nil
	}
	return cp
}

// thaw is what an unfreeze of slug would do, for the plan.
func (fz *Freezer) thaw(slug, status string) *fleet.ThawFacts {
	h := &fleet.ThawFacts{Paused: status == "paused"}
	col := fz.a.col
	if co, ok := col.coordPane(slug); ok && co.PaneID != "" && !co.AgentExited {
		h.CoordLive = true
	}
	e, ok := fz.store.Get(slug)
	if !ok {
		return h
	}
	cp := fz.checkpointOf(slug, e)
	if cp == nil {
		return h
	}
	h.HasCheckpoint = true
	for _, t := range cp.Threads {
		raw, alive, ok := col.raw(slug, t.ID)
		if !ok || raw.Status == "resolved" || (alive && raw.PaneID != "") {
			continue
		}
		th := fleet.ThawThread{ID: t.ID, Agent: t.Agent, Session: t.Session}
		th.Resume = fleet.ResumeArgs(t.Agent, t.Session) != nil && t.Cwd != ""
		h.Threads = append(h.Threads, th)
	}
	return h
}

// freeze runs one project's freeze. Under a.mu (one write at a time).
func (fz *Freezer) freeze(ctx context.Context, s fleet.Step, batch string) (string, error) {
	slug := s.Slug
	force := len(s.Args) == 1 && s.Args[0] == "force"
	col := fz.a.col
	if _, ok := fz.store.Get(slug); ok {
		return "", fmt.Errorf("%s is already frozen", slug)
	}
	status := ""
	for _, p := range col.Snapshot().Projects {
		if p.Slug == slug {
			status = p.Status
		}
	}
	if status == "" {
		return "", fmt.Errorf("no project %s", slug)
	}
	fz.sample()
	ps, busy := col.projectPanes(slug)
	if len(busy) > 0 && !force {
		return "", fmt.Errorf("%s since the preview: nothing was stopped", strings.Join(busy, ", "))
	}
	now := fz.now()
	cp := &Checkpoint{Version: 1, Slug: slug, FrozenAt: now.UTC().Format(time.RFC3339), Batch: batch, StatusBefore: status,
		Coordinators: []cpPane{}, Threads: []cpThread{}, Leftovers: []cpLeftover{}}
	for _, p := range ps {
		pane := cpPane{Pane: p.Pane, Tab: p.Tab, Workspace: p.Workspace, Agent: p.Agent, Session: p.Session, Cwd: p.Cwd, Profile: p.Profile, RSS: p.RSS}
		cp.RSS += p.RSS
		switch p.Kind {
		case "coordinator":
			cp.Coordinators = append(cp.Coordinators, pane)
		case "thread":
			cp.Threads = append(cp.Threads, cpThread{ID: p.Thread, Title: p.Title, Profile: p.Profile, AgentName: p.AgentName, Live: p.Status, State: p.State, cpPane: pane})
		default:
			cp.Leftovers = append(cp.Leftovers, cpLeftover{Pane: p.Pane, Thread: p.Thread, Agent: p.Agent})
		}
	}
	// 1. The checkpoint, before anything stops.
	cpPath := ""
	if dir := fz.store.checkpointDir(); dir != "" {
		b, _ := json.MarshalIndent(cp, "", "  ")
		cpPath = filepath.Join(dir, fmt.Sprintf("%s-%s.json", slug, now.UTC().Format("20060102T150405Z")))
		if err := writeAtomic(cpPath, append(b, '\n')); err != nil {
			return "", fmt.Errorf("checkpoint: %w; nothing was stopped", err)
		}
	} else {
		cpPath = "memory:" + slug + "-" + now.UTC().Format("20060102T150405Z")
		fz.mu.Lock()
		fz.mem[cpPath] = cp
		fz.mu.Unlock()
	}
	var out []string
	out = append(out, "checkpoint "+tildePath(cpPath))
	// 2. Pause: the ticker leaves it alone from here on.
	if status == "active" {
		o, err := fz.a.hpLocked(time.Minute, "", "pause", slug)
		if err != nil {
			if !strings.HasPrefix(cpPath, "memory:") {
				os.Remove(cpPath)
			}
			return "", fmt.Errorf("pause: %s; nothing was closed", failed(err).Error)
		}
		out = append(out, o)
	}
	// 3. Close: threads, leftovers, then coordinators.
	var closed int
	var freed uint64
	var left []string
	for _, kind := range []string{"thread", "leftover", "coordinator"} {
		for _, p := range ps {
			if p.Kind != kind {
				continue
			}
			b, err := run(ctx, 10*time.Second, col.cfg.Herdr, "pane", "close", p.Pane)
			code, msg := herdrError(b, err)
			switch {
			case code == "" && err == nil, code == "pane_not_found":
				closed++
				freed += p.RSS
			case code == "confirmation_required":
				left = append(left, fmt.Sprintf("%s (%s %s: herdr would close a whole worktree group; close it in herdr)", p.Pane, kind, orNone(p.Thread)))
			default:
				left = append(left, fmt.Sprintf("%s (%s)", p.Pane, strings.TrimSpace(code+" "+msg)))
			}
		}
	}
	c := fmt.Sprintf("closed %s", plural(closed, "pane", "panes"))
	if freed > 0 {
		c += " (~" + fleet.MemText(freed) + ")"
	}
	out = append(out, c)
	if len(left) > 0 {
		out = append(out, "left open: "+strings.Join(left, "; "))
	}
	e := FrozenEntry{FrozenAt: cp.FrozenAt, By: auditActor, Batch: batch, Checkpoint: cpPath, StatusBefore: status, FreedRSS: freed, PanesClosed: closed, LeftOpen: left}
	if err := fz.store.Set(slug, e); err != nil {
		return strings.Join(out, "; "), fmt.Errorf("frozen.json: %w (the project is paused and its panes closed, but Dash did not record it frozen)", err)
	}
	return strings.Join(out, "; "), nil
}

// unfreeze runs one project's unfreeze. Under a.mu.
func (fz *Freezer) unfreeze(ctx context.Context, s fleet.Step) (string, error) {
	slug := s.Slug
	threads := len(s.Args) == 1 && s.Args[0] == "threads"
	e, ok := fz.store.Get(slug)
	if !ok {
		return "", fmt.Errorf("%s is not frozen", slug)
	}
	status := ""
	for _, p := range fz.a.col.Snapshot().Projects {
		if p.Slug == slug {
			status = p.Status
		}
	}
	h := fz.thaw(slug, status)
	var out []string
	if h.Paused {
		o, err := fz.a.hpLocked(time.Minute, "", "resume", slug)
		if err != nil {
			return "", fmt.Errorf("resume: %s; still frozen", failed(err).Error)
		}
		out = append(out, o)
	}
	if err := fz.store.Delete(slug); err != nil {
		return strings.Join(out, "; "), fmt.Errorf("frozen.json: %w", err)
	}
	if !h.CoordLive {
		o, err := fz.a.hpLocked(3*time.Minute, "", "open", slug)
		if err != nil {
			return strings.Join(append(out, "unfrozen"), "; "), fmt.Errorf("unfrozen, but open failed: %s", failed(err).Error)
		}
		out = append(out, o)
	}
	if !threads {
		return strings.Join(out, "; "), nil
	}
	cp := fz.checkpointOf(slug, e)
	byID := map[string]cpThread{}
	if cp != nil {
		for _, t := range cp.Threads {
			byID[t.ID] = t
		}
	}
	var errs []string
	for _, th := range h.Threads {
		t := byID[th.ID]
		if th.Resume {
			o, err := fz.resumeNative(ctx, slug, t)
			if err == nil {
				out = append(out, o)
				continue
			}
			errs = append(errs, fmt.Sprintf("%s: native resume failed (%v)", th.ID, err))
			continue
		}
		o, err := fz.a.hpLocked(time.Minute, "", "thread", "restart", slug, th.ID)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: thread restart: %s", th.ID, failed(err).Error))
			continue
		}
		out = append(out, o)
	}
	if len(errs) > 0 {
		return strings.Join(out, "; "), fmt.Errorf("unfrozen; %s", strings.Join(errs, "; "))
	}
	return strings.Join(out, "; "), nil
}

// resumeNative starts t's agent again on its native session in a new pane
// in its folder: a tab in its old workspace when that still has panes,
// else a workspace of its own. herdr's `agent start` names the agent as
// herdr-projects named it, so the ticker finds it again.
func (fz *Freezer) resumeNative(ctx context.Context, slug string, t cpThread) (string, error) {
	col := fz.a.col
	args := fleet.ResumeArgs(t.Agent, t.Session)
	if args == nil || t.Cwd == "" {
		return "", errors.New("no native session to resume")
	}
	label := t.ID
	if t.Title != "" {
		label += " · " + t.Title
	}
	wsLive := false
	if t.Workspace != "" {
		col.mu.Lock()
		for _, pn := range col.panes {
			if pn.WorkspaceID == t.Workspace {
				wsLive = true
				break
			}
		}
		col.mu.Unlock()
	}
	var b []byte
	var err error
	if wsLive {
		b, err = run(ctx, 15*time.Second, col.cfg.Herdr, "tab", "create", "--workspace", t.Workspace, "--cwd", t.Cwd, "--label", label, "--no-focus")
	} else {
		b, err = run(ctx, 15*time.Second, col.cfg.Herdr, "workspace", "create", "--cwd", t.Cwd, "--label", slug+" "+label, "--no-focus")
	}
	if code, msg := herdrError(b, err); code != "" || err != nil {
		return "", fmt.Errorf("new pane: %s", strings.TrimSpace(code+" "+msg))
	}
	var doc struct {
		Result struct {
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &doc) != nil || !validPane(doc.Result.RootPane.PaneID) {
		return "", errors.New("herdr did not say which pane it made")
	}
	pane := doc.Result.RootPane.PaneID
	name := t.AgentName
	if name == "" {
		name = "hp-" + slug + "-" + t.ID
	}
	argv := append([]string{"agent", "start", name, "--kind", t.Agent, "--pane", pane, "--"}, args...)
	b, err = run(ctx, 70*time.Second, col.cfg.Herdr, argv...)
	if code, msg := herdrError(b, err); code != "" || err != nil {
		return "", fmt.Errorf("agent start in %s: %s", pane, strings.TrimSpace(code+" "+msg))
	}
	return fmt.Sprintf("%s: resumed %s session %s in pane %s", t.ID, t.Agent, t.Session, pane), nil
}

// ---------------------------------------------------------------- API

type frozenWarning struct {
	Slug  string             `json:"slug"`
	Panes []fleet.FreezePane `json:"panes"`
}

type frozenOut struct {
	Path     string          `json:"path"`
	Error    string          `json:"error,omitempty"`
	Projects []frozenProject `json:"projects"`
	Warnings []frozenWarning `json:"warnings"`
	FreedRSS uint64          `json:"freed_rss"` // sum of the RSS each freeze closed (an estimate: at freeze time)
}

type frozenProject struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	FrozenEntry
	Status string `json:"status"` // herdr-projects' status now
	Live   int    `json:"live"`
}

func (fz *Freezer) report() frozenOut {
	o := frozenOut{Path: tildePath(fz.store.path), Error: fz.store.err, Projects: []frozenProject{}, Warnings: []frozenWarning{}}
	names := map[string][2]string{}
	for _, p := range fz.a.col.Snapshot().Projects {
		names[p.Slug] = [2]string{p.Name, p.Status}
	}
	all := fz.store.All()
	slugs := make([]string, 0, len(all))
	for s := range all {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	for _, s := range slugs {
		e := all[s]
		e.Checkpoint = tildePath(e.Checkpoint)
		ps, _ := fz.a.col.projectPanes(s)
		fp := frozenProject{Slug: s, Name: names[s][0], Status: names[s][1], FrozenEntry: e, Live: len(ps)}
		if fp.Name == "" {
			fp.Name = s
		}
		o.Projects = append(o.Projects, fp)
		o.FreedRSS += e.FreedRSS
		if len(ps) > 0 {
			w := frozenWarning{Slug: s}
			for _, p := range ps {
				w.Panes = append(w.Panes, p.FreezePane)
			}
			o.Warnings = append(o.Warnings, w)
		}
	}
	return o
}

func (fz *Freezer) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/frozen", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, fz.report())
	})
}

// startupCheck waits for the first full snapshot, then logs every frozen
// project that has live panes (herdr restored them, someone opened it).
// The Master window flags them for as long as they run.
func (fz *Freezer) startupCheck(ctx context.Context) {
	for i := 0; i < 120; i++ {
		if s := fz.a.col.Snapshot(); s.GeneratedAt != "" && len(s.Projects) > 0 {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	r := fz.report()
	log.Printf("frozen projects: %d (%s)", len(r.Projects), r.Path)
	for _, w := range r.Warnings {
		var ps []string
		for _, p := range w.Panes {
			ps = append(ps, p.Pane+" "+p.Kind)
		}
		log.Printf("frozen project %s has %d live pane(s) after start: %s (close them or unfreeze it)", w.Slug, len(w.Panes), strings.Join(ps, ", "))
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
