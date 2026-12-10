package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config names the data sources and the write settings. Every external
// command the collector runs is read-only; writes live in actions.go.
type Config struct {
	SessionProfiles string
	OpencodeDB      string
	RoutingConfig   string // routing.toml (internal/routing); stage 1 previews only
	FleetConfig     string // fleet.toml (internal/fleet); the Master window reads it
	FleetAudit      string // the fleet audit log; default <root>/.fleet/audit.jsonl
	FleetConfirmTTL time.Duration
	FrozenState     string // frozen.json (freeze.go); "off" keeps the frozen set in memory
	NightConfig     string // Night mode's settings (night.go); "" keeps them in memory

	Auth          string
	ReadOnly      bool
	WriteBurst    int
	WritePerMin   int
	Root          string
	HerdrProjects string
	ReadModel     string // "cli": run herdr-projects list/thread list; "go": internal/projects in process
	Herdr         string
	GH            string
	ClaudeDir     string
	CodexDir      string
	Poll          time.Duration // herdr pane list
	ThreadsEvery  time.Duration // herdr-projects thread list, projects with open threads
	QuietEvery    time.Duration // projects whose threads are all resolved
	ThreadsMaxAge time.Duration // re-list an unchanged project at least this often
	NewWorkAfter  time.Duration // an agent idle this long, then working again, has new work (newwork.go)
	GHEvery       time.Duration
	Memex         string          // memex binary, "" when transcript search is off
	MemexTimeout  time.Duration   // per memex search
	MemexPerMin   int             // memex searches a minute (cached queries are free)
	Voice         VoiceConfig     // optional Cloudflare Workers AI, env only
	STT           STTConfig       // optional local speech-to-text sidecar, env only
	Usage         UsageConfig     // optional plan/provider usage strip, see usage.go
	Decisions     DecisionsConfig // the Decisions inbox (decisions.go)
	Proc          string          // /proc to read machine and agent load from, "off" for none (sysstat.go)
	Cgroup        string          // cgroup v2 root, for the herdr server's memory limits (memmap.go)
	PSSEvery      time.Duration   // smaps_rollup at most this often while a Memory map is open
	MemHistEvery  time.Duration   // a memory history point per owner this often
	PublicURL     string          // optional https://host[:port] that remote plain-http page loads go to
	Build         string          // id of the embedded frontend; open pages reload when it changes
}

// RawThread is one row of `herdr-projects thread list <slug> --json`.
type RawThread struct {
	liveAtFetch      string   // the pane's agent status when herdr-projects grouped it
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Status           string   `json:"status"`
	Group            string   `json:"group"`
	GroupToken       string   `json:"group_token"`
	LastState        string   `json:"last_state"`
	Activity         string   `json:"activity"`
	Percent          int      `json:"percent"`
	Agent            string   `json:"agent"`
	Profile          string   `json:"profile"`
	Kind             string   `json:"kind"`
	PaneID           string   `json:"pane_id"`
	TabID            string   `json:"tab_id"`
	WorkspaceID      string   `json:"workspace_id"`
	Branch           string   `json:"branch"`
	Origin           string   `json:"origin"`
	PR               string   `json:"pr"`
	PRState          string   `json:"pr_state"`
	PRReview         string   `json:"pr_review"`
	Created          string   `json:"created"`
	Updated          string   `json:"updated"`
	LastStateChange  string   `json:"last_state_change"`
	LastReportChange string   `json:"last_report_change"`
	Next             []string `json:"next"`
	Note             string   `json:"note"`
	StateLine        string   `json:"state_line"`
	Error            string   `json:"error"`
	Machine          string   `json:"machine"`
	ThreadDir        string   `json:"thread_dir"`
	ReportHash       string   `json:"report_hash"`
	AckedReportHash  string   `json:"acked_report_hash"`
	ResolvedReason   string   `json:"resolved_reason"`
	WorktreePath     string   `json:"worktree_path"`
	Cwd              string   `json:"cwd"`
	Repo             string   `json:"repo"`
	AgentName        string   `json:"agent_name"`
	// The launch: accepted, placed, agent started, brief delivered.
	PromptPending  bool   `json:"prompt_pending"`
	LaunchAttempts int    `json:"launch_attempts"`
	LaunchedAt     string `json:"launched_at"`
	BriefStuck     bool   `json:"brief_stuck"`
}

type Pane struct {
	PaneID        string `json:"pane_id"`
	TabID         string `json:"tab_id"`
	WorkspaceID   string `json:"workspace_id"`
	Agent         string `json:"agent"`
	AgentStatus   string `json:"agent_status"`
	TerminalID    string `json:"terminal_id"`
	Cwd           string `json:"cwd"`
	ForegroundCwd string `json:"foreground_cwd"`
	// DisplayAgent is the pane's name in herdr's sidebar; herdr-projects
	// names a thread's pane "t-NNNN · title" (leftover.go).
	DisplayAgent string `json:"display_agent"`
	AgentSession *struct {
		Agent string `json:"agent"`
		Value string `json:"value"`
	} `json:"agent_session"`
	// herdr-projects' sidebar tokens; hp_sub is its state line ("needs you · ~40%").
	Tokens map[string]any `json:"tokens"`
}

func (p Pane) session() string {
	if p.AgentSession == nil {
		return ""
	}
	return p.AgentSession.Value
}

// liveCoord is one row of `.state/coordinators.json`: the coordinator panes
// the herdr-projects ticker last saw.
type liveCoord struct {
	PaneID         string `json:"pane_id"`
	TabID          string `json:"tab_id"`
	Agent          string `json:"agent"`
	StateChangeSeq uint64 `json:"state_change_seq"`
	PairSince      string `json:"pair_since"`
	AgentSession   string `json:"agent_session"`
}

// coordRecord is `.state/coordinator.json`: the pane `open` last started.
type coordRecord struct {
	PaneID       string `json:"pane_id"`
	TabID        string `json:"tab_id"`
	WorkspaceID  string `json:"workspace_id"`
	Cwd          string `json:"cwd"`
	Agent        string `json:"agent"`
	AgentSession string `json:"agent_session"`
	Profile      string `json:"profile"`
	Updated      string `json:"updated"`
}

// Coordinator is a project's coordinator as the page sees it. State is
// blocked, waiting (herdr-projects says it needs you), working, idle, or
// none when no live pane can be identified.
type Coordinator struct {
	Session SessionDetails `json:"session"`

	PaneID string `json:"pane_id"`
	TabID  string `json:"tab_id"`
	Agent  string `json:"agent"`
	// RecordedAgent: the harness herdr-projects recorded starting it (the
	// Agent filter marks a coordinator whose live agent differs).
	RecordedAgent string `json:"recorded_agent,omitempty"`
	LiveStatus    string `json:"live_status"`
	State         string `json:"state"`
	Activity      string `json:"activity"`
	LastActivity  string `json:"last_activity"`
	// StateSince: when its live state last changed (the ticker's
	// pair_since), for the Master window's "quiet for 60 s" check.
	StateSince string       `json:"state_since,omitempty"`
	NeedsYou   bool         `json:"needs_you"`
	Prompt     *Prompt      `json:"prompt,omitempty"`
	Images     ImageSupport `json:"images"`
	// AgentExited: the pane is there but its agent is not (crashed, quit);
	// Resumable: `open` would resume the recorded session.
	AgentExited bool `json:"agent_exited,omitempty"`
	Resumable   bool `json:"resumable,omitempty"`
}

type ghPR struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	HeadRefName string `json:"headRefName"`
}

type Project struct {
	Slug    string         `json:"slug"`
	Name    string         `json:"name"`
	Goal    string         `json:"goal"`
	Status  string         `json:"status"`
	Summary string         `json:"summary"`
	Counts  map[string]int `json:"counts"`
	Inbox   int            `json:"inbox"`
	// Resolved counts the project's resolved threads: the live stream
	// leaves them out (stream.go), the page still shows how many.
	Resolved int `json:"resolved"`
	// MaxParallel is max_parallel_threads from PROJECT.md (herdr-projects
	// warns past it; it does not hold threads back).
	MaxParallel int `json:"max_parallel"`
	// Orphans are agent panes carrying the project's hp tokens that match
	// none of its threads; Leftovers counts them and every resolved
	// thread's live panes (leftover.go).
	Orphans   []LeftoverPane `json:"orphans,omitempty"`
	Leftovers int            `json:"leftovers,omitempty"`
	// LeftoverAgents: those of Leftovers with an agent still in them (the
	// rest are shells left after the agent exited).
	LeftoverAgents int    `json:"leftover_agents,omitempty"`
	Error          string `json:"error,omitempty"`
	// EventsSig changes when the project's thread timelines may have
	// (timeline.go): pages refetch /api/project/{slug}/timeline then.
	EventsSig string `json:"events_sig"`

	Coordinator Coordinator `json:"coordinator"`
	// Frozen: Dash froze it (freeze.go); nil otherwise. Distinct from a
	// paused status: a paused project may still run agents.
	Frozen *FrozenMark `json:"frozen,omitempty"`
}

type Thread struct {
	Session SessionDetails `json:"session"`

	Key        string `json:"key"`
	Project    string `json:"project"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	State      string `json:"state"`
	Group      string `json:"group"`
	LiveStatus string `json:"live_status"`
	Activity   string `json:"activity"`
	Percent    int    `json:"percent"`
	Agent      string `json:"agent"`
	// LiveAgent: the agent herdr sees in the thread's pane now (Agent is
	// what herdr-projects recorded at launch); empty without a live pane.
	LiveAgent string `json:"live_agent,omitempty"`
	Profile   string `json:"profile,omitempty"`
	Kind      string `json:"kind"`
	PaneID    string `json:"pane_id"`
	TabID     string `json:"tab_id"`
	PaneAlive bool   `json:"pane_alive"`
	// AgentExited: the pane is there but its agent is not (crashed, quit),
	// for a thread that is neither resolved nor being launched.
	AgentExited  bool     `json:"agent_exited,omitempty"`
	Launch       *Launch  `json:"launch,omitempty"`
	Branch       string   `json:"branch"`
	PR           string   `json:"pr"`
	PRState      string   `json:"pr_state"`
	Created      string   `json:"created"`
	Updated      string   `json:"updated"`
	LastActivity string   `json:"last_activity"`
	NeedsYou     bool     `json:"needs_you"`
	Acked        bool     `json:"acked"`
	Note         string   `json:"note"`
	Error        string   `json:"error,omitempty"`
	Next         []string `json:"next"`
	Prompt       *Prompt  `json:"prompt,omitempty"`
	// Leftover: the live panes of a resolved thread (state "leftover"),
	// whose agents still run and hold memory (leftover.go).
	Leftover []LeftoverPane `json:"leftover,omitempty"`
	// Images says whether the chat box may send images, and why not.
	Images ImageSupport `json:"images"`
	// RunStarted: new work arrived (newwork.go) and the agent has not
	// reported on it yet; percent and activity are then empty, and the
	// previous run's last values are in PrevPercent and PrevActivity.
	RunStarted   string `json:"run_started,omitempty"`
	PrevPercent  int    `json:"prev_percent,omitempty"`
	PrevActivity string `json:"prev_activity,omitempty"`

	hasReport bool // a report to acknowledge (the Master window counts unacked ones)
}

type Snapshot struct {
	Build       string    `json:"build"`
	GeneratedAt string    `json:"generated_at"`
	Projects    []Project `json:"projects"`
	Threads     []Thread  `json:"threads"`
	PRsChecked  bool      `json:"prs_checked"`
	Errors      []string  `json:"errors"`
	Version     uint64    `json:"version"` // the live stream's (stream.go)
}

type projectRaw struct {
	Project
	threads   []RawThread
	fetched   time.Time
	hasOpen   bool
	listError string
	sig       uint64 // files and panes as of the last good thread list
	coords    []liveCoord
	record    coordRecord
	inboxSig  string // inbox/ and inbox/done/ as of the last tick (timeline.go)
}

type Collector struct {
	sessionCache map[string]sessionCacheEntry
	files        map[string]decodedFile // config files, see decoded

	cfg    Config
	rm     readModel    // --read-model go
	frozen *FrozenStore // frozen projects (freeze.go)

	mu         sync.Mutex
	projects   map[string]*projectRaw
	order      []string
	panes      map[string]Pane
	panesErr   string
	prs        map[string]ghPR // repo + "#" + branch
	prsChecked bool
	transcript map[string]transcriptHit
	stampLogs  stampStore // message times per transcript (stamps.go)
	snap       Snapshot
	stream     streamState // what the live stream last sent (stream.go)
	subs       map[*Sub]struct{}
	sys        *SysMon
	memSubs    map[*MemSub]struct{} // open Memory maps (memmap.go)
	memLast    *MemFrame            // the last Memory map frame
	owners     map[string]paneOwner // pane id -> thread or coordinator, for sys
	screens    map[string]screenHit
	history    map[string]screenHit
	cols       map[string]colsHit     // pane -> its width, from herdr's layout
	paneLocks  map[string]*sync.Mutex // one pane read at a time per pane
	burst      map[string]time.Time   // pane -> read its screen fast until
	prompts    map[string]*Prompt     // blocked pane -> the prompt it shows
	onPrompts  func()                 // after each prompt refresh (Night mode, night.go)
	kick       chan struct{}
	listSig    uint64    // root files and panes as of the last `list`
	listAt     time.Time // when `list` last ran
	listOut    []byte
	panesHash  uint64        // the last pane list's bytes, for the leftover cache
	panesSeen  bool          // a pane list has been read
	leftover   leftoverCache // leftover.go

	// Thread timelines (timeline.go): progress changes seen between thread
	// lists, the count per project (part of EventsSig), built answers.
	progress  map[string][]TLEvent
	progressN map[string]int
	timelines map[string]tlAnswer
	tlMu      sync.Mutex        // parsing inbox items, outside c.mu
	tlFiles   map[string]tlFile // inbox item path -> parsed (tlMu)

	nw newWorkState // progress resets on new work (newwork.go)
}

type transcriptHit struct {
	path    string
	checked time.Time
}

type screenHit struct {
	text  string
	raw   string // with escapes, for the prompt parser and screen boxes
	lines int    // lines asked for (history reads)
	at    time.Time
}

func NewCollector(cfg Config) *Collector {
	return &Collector{
		cfg:          cfg,
		frozen:       NewFrozenStore(cfg.FrozenState),
		sessionCache: map[string]sessionCacheEntry{},
		files:        map[string]decodedFile{},
		projects:     map[string]*projectRaw{},
		panes:        map[string]Pane{},
		prs:          map[string]ghPR{},
		transcript:   map[string]transcriptHit{},
		subs:         map[*Sub]struct{}{},
		sys:          NewSysMon(cfg.Proc, cfg.Poll, MemOpts{Cgroup: cfg.Cgroup, PSSEvery: cfg.PSSEvery, HistEvery: cfg.MemHistEvery}),
		memSubs:      map[*MemSub]struct{}{},
		owners:       map[string]paneOwner{},
		screens:      map[string]screenHit{},
		history:      map[string]screenHit{},
		cols:         map[string]colsHit{},
		paneLocks:    map[string]*sync.Mutex{},
		burst:        map[string]time.Time{},
		prompts:      map[string]*Prompt{},
		progressN:    map[string]int{},
		kick:         make(chan struct{}, 1),
		snap:         Snapshot{Projects: []Project{}, Threads: []Thread{}, Errors: []string{}},
	}
}

func run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	return runIn(ctx, timeout, "", name, args...)
}

// runIn runs name with args (no shell), feeding stdin when it is not empty.
func runIn(ctx context.Context, timeout time.Duration, stdin string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	// On timeout kill the whole process group, and stop waiting for output
	// soon after: a grandchild (herdr under herdr-projects, sleep under sh)
	// can hold the pipe open long after the command itself was killed.
	killGroupOnCancel(cmd)
	cmd.WaitDelay = 500 * time.Millisecond
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return out, &cmdError{cmd: filepath.Base(name) + " " + strings.Join(args, " "), err: err, stderr: msg}
	}
	return out, nil
}

// cmdError keeps the command's own message apart, so the page can show it
// without the command line (and its paths).
type cmdError struct {
	cmd    string
	err    error
	stderr string
}

func (e *cmdError) Error() string { return fmt.Sprintf("%s: %v %s", e.cmd, e.err, e.stderr) }

// Message is what the command said, else how it failed.
func (e *cmdError) Message() string {
	if e.stderr != "" {
		return strings.TrimPrefix(e.stderr, "herdr-projects: ")
	}
	return e.err.Error()
}

// Run blocks, polling until ctx is done. One collector serves every client.
func (c *Collector) Run(ctx context.Context) {
	c.refreshPanes(ctx) // first: the thread lists are keyed to the panes
	c.refreshThreads(ctx, true)
	c.refreshOpencode(ctx)
	c.refreshPrompts(ctx)
	c.promptsDone()
	c.rebuild()
	c.refreshPRs(ctx)
	c.rebuild()
	c.SweepImages()

	paneT := time.NewTicker(c.cfg.Poll)
	sweepT := time.NewTicker(time.Hour)
	defer sweepT.Stop()
	threadT := time.NewTicker(c.cfg.ThreadsEvery)
	ghT := time.NewTicker(c.cfg.GHEvery)
	defer paneT.Stop()
	defer threadT.Stop()
	defer ghT.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-paneT.C:
			c.refreshPanes(ctx)
			c.refreshOpencode(ctx)
			c.refreshPrompts(ctx)
			c.promptsDone()
			if c.watched() {
				c.SampleSystem()
			}
		case <-threadT.C:
			c.refreshThreads(ctx, false)
		case <-ghT.C:
			c.refreshPRs(ctx)
		case <-sweepT.C:
			c.SweepImages()
			continue
		case <-c.kick: // a write just landed: show its effect now
			c.refreshPanes(ctx)
			c.refreshOpencode(ctx)
			c.refreshThreads(ctx, false)
			c.refreshPrompts(ctx)
			c.promptsDone()
		}
		c.rebuild()
	}
}

func (c *Collector) refreshPanes(ctx context.Context) {
	out, err := run(ctx, 5*time.Second, c.cfg.Herdr, "pane", "list")
	var doc struct {
		Result struct {
			Panes []Pane `json:"panes"`
		} `json:"result"`
	}
	if err == nil {
		err = json.Unmarshal(out, &doc)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.panesErr = err.Error()
		return
	}
	c.panesErr = ""
	h := fnv.New64a()
	h.Write(out)
	c.panesHash = h.Sum64()
	c.notePanes(doc.Result.Panes, !c.panesSeen, time.Now())
	c.panesSeen = true
	c.panes = map[string]Pane{}
	live := map[string]bool{}
	for _, p := range doc.Result.Panes {
		c.panes[p.PaneID] = p
		live[p.session()] = true
	}
	// Sessions are only looked up for live panes: forget the ones gone, so
	// the caches do not grow with every session the machine ever ran.
	paths := map[string]bool{}
	for id, hit := range c.transcript {
		if live[id] {
			paths[hit.path] = true
		} else {
			delete(c.transcript, id)
		}
	}
	for k := range c.sessionCache {
		if id, ok := strings.CutPrefix(k, "opencode:"); ok && !live[id] || !ok && !paths[k] {
			delete(c.sessionCache, k)
		}
	}
	// A switch updates coordinator.json before the ticker updates its live
	// list. Read both records with each pane poll so availability follows the
	// new pane without waiting for the slower thread poll.
	for _, slug := range c.order {
		if p := c.projects[slug]; p != nil {
			p.coords, p.record, p.Inbox = readCoordState(filepath.Join(c.cfg.Root, slug))
			p.inboxSig = eventsSig(filepath.Join(c.cfg.Root, slug), 0)
		}
	}
}

var countRe = regexp.MustCompile(`([A-Za-z ]+): (\d+)`)

// refreshThreads runs `list`, then `thread list` for each project that may
// have changed. Both are skipped while what herdr-projects derives them
// from is unchanged: the files under each project's threads/ and .state/
// and the panes. ThreadsMaxAge (QuietEvery for projects with only resolved
// threads) bounds how long a skipped answer is trusted.
func (c *Collector) refreshThreads(ctx context.Context, all bool) {
	now := time.Now()
	files := map[string]uint64{}
	inboxSigs := map[string]string{}
	rootSig := fnv.New64a()
	ents, _ := os.ReadDir(c.cfg.Root)
	for _, e := range ents {
		if e.IsDir() && slugRe.MatchString(e.Name()) {
			dir := filepath.Join(c.cfg.Root, e.Name())
			files[e.Name()] = statSig(filepath.Join(dir, "PROJECT.md"), filepath.Join(dir, "threads"), filepath.Join(dir, ".state"), filepath.Join(dir, "inbox"))
			fmt.Fprintf(rootSig, "%s %x\n", e.Name(), files[e.Name()])
			inboxSigs[e.Name()] = eventsSig(dir, 0)
		}
	}
	c.mu.Lock()
	fmt.Fprintf(rootSig, "%x", c.panesSig(nil))
	sig := rootSig.Sum64()
	out := c.listOut
	if all || out == nil || sig != c.listSig || now.Sub(c.listAt) >= c.cfg.ThreadsMaxAge {
		out = nil
	}
	c.mu.Unlock()
	if out == nil {
		var err error
		out, err = c.hpList(ctx)
		if err != nil {
			log.Printf("list: %v", err)
			return
		}
		c.mu.Lock()
		c.listOut, c.listSig, c.listAt = out, sig, now
		c.mu.Unlock()
	}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) < 2 || !slugRe.MatchString(f[0]) {
			continue
		}
		slug := f[0]
		order = append(order, slug)
		summary := ""
		if len(f) == 3 {
			summary = f[2]
		}
		counts := map[string]int{}
		for _, m := range countRe.FindAllStringSubmatch(summary, -1) {
			var n int
			fmt.Sscan(m[2], &n)
			counts[strings.TrimSpace(m[1])] = n
		}
		c.mu.Lock()
		p := c.projects[slug]
		if p == nil {
			p = &projectRaw{}
			c.projects[slug] = p
		}
		p.Slug, p.Status, p.Summary, p.Counts = slug, f[1], summary, counts
		p.Name, p.Goal, p.MaxParallel = readProjectMeta(filepath.Join(c.cfg.Root, slug, "PROJECT.md"))
		p.coords, p.record, p.Inbox = readCoordState(filepath.Join(c.cfg.Root, slug))
		p.inboxSig = inboxSigs[slug]
		if p.Name == "" {
			p.Name = slug
		}
		h := fnv.New64a()
		fmt.Fprintf(h, "%s\n%x\n%x", line, files[slug], c.panesSig(p.threads))
		psig := h.Sum64()
		quiet := len(counts) == 0 || (len(counts) == 1 && counts["Resolved"] > 0)
		maxAge := c.cfg.ThreadsMaxAge
		if quiet {
			maxAge = max(maxAge, c.cfg.QuietEvery)
		}
		due := all || p.fetched.IsZero() || psig != p.sig || now.Sub(p.fetched) >= maxAge
		c.mu.Unlock()
		if !due {
			continue
		}
		if len(counts) == 0 {
			c.mu.Lock()
			p.threads, p.fetched, p.listError, p.sig = nil, now, "", psig
			c.mu.Unlock()
			continue
		}
		tout, terr := c.hpThreadList(ctx, slug)
		var rows []RawThread
		if terr == nil {
			terr = json.Unmarshal(tout, &rows)
		}
		c.mu.Lock()
		p.fetched = now
		if terr != nil {
			p.listError = terr.Error()
			p.sig = 0 // try again next tick
		} else {
			p.listError = ""
			if !p.fetched.IsZero() && p.threads != nil {
				c.recordProgress(slug, p.threads, rows, now)
			}
			for i := range rows {
				rows[i].liveAtFetch = c.panes[rows[i].PaneID].AgentStatus
			}
			p.threads = rows
			// The new rows may name new panes: hash those, so the next tick
			// compares like with like.
			h := fnv.New64a()
			fmt.Fprintf(h, "%s\n%x\n%x", line, files[slug], c.panesSig(rows))
			p.sig = h.Sum64()
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.order = order
	c.mu.Unlock()
}

// panesSig hashes what herdr-projects reads from the panes of threads (all
// panes when threads is nil): ids, status, session and its tokens. herdr's
// own counters and spinner titles are not decoded, so they never count.
// Called with c.mu held.
func (c *Collector) panesSig(threads []RawThread) uint64 {
	h := fnv.New64a()
	enc := json.NewEncoder(h)
	if threads == nil {
		ids := make([]string, 0, len(c.panes))
		for id := range c.panes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			enc.Encode(c.panes[id])
		}
		return h.Sum64()
	}
	for _, t := range threads {
		if pn, ok := c.panes[t.PaneID]; ok {
			enc.Encode(pn)
		} else {
			fmt.Fprintf(h, "%s gone\n", t.PaneID)
		}
	}
	return h.Sum64()
}

// statSig hashes the name, size and mtime of each path and, for folders,
// of every entry in it (one level).
func statSig(paths ...string) uint64 {
	h := fnv.New64a()
	add := func(p string, fi os.FileInfo) {
		fmt.Fprintf(h, "%s %d %d\n", p, fi.Size(), fi.ModTime().UnixNano())
	}
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			fmt.Fprintf(h, "%s -\n", p)
			continue
		}
		add(p, fi)
		if !fi.IsDir() {
			continue
		}
		ents, _ := os.ReadDir(p)
		for _, e := range ents {
			if fi, err := e.Info(); err == nil {
				add(e.Name(), fi)
			}
		}
	}
	return h.Sum64()
}

// readCoordState reads the coordinator records herdr-projects keeps and
// counts the open inbox items (inbox/done/ holds handled ones).
func readCoordState(dir string) (coords []liveCoord, rec coordRecord, inbox int) {
	if b, err := os.ReadFile(filepath.Join(dir, ".state/coordinators.json")); err == nil {
		json.Unmarshal(b, &coords)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".state/coordinator.json")); err == nil {
		json.Unmarshal(b, &rec)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "inbox"))
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			inbox++
		}
	}
	return
}

// coordinator identifies a project's live coordinator pane without guessing:
// a pane the ticker listed that is still in `herdr pane list` with the same
// session, else the pane `open` recorded if it still runs in the project
// folder. Called with c.mu held.
func (c *Collector) coordinator(p *projectRaw) Coordinator {
	var pane Pane
	var since, tab string
	// The record is updated synchronously by `open` when a coordinator is
	// switched. Prefer its verified pane while the ticker's list catches up.
	if pn, ok := c.panes[p.record.PaneID]; ok && p.record.PaneID != "" && p.record.Cwd != "" &&
		(pn.Cwd == p.record.Cwd || pn.ForegroundCwd == p.record.Cwd) &&
		(p.record.TabID == "" || pn.TabID == p.record.TabID) &&
		(p.record.WorkspaceID == "" || pn.WorkspaceID == p.record.WorkspaceID) {
		pane, since, tab = pn, p.record.Updated, p.record.TabID
	}
	recordSelected := pane.PaneID != ""
	var best *liveCoord
	for i := range p.coords {
		lc := &p.coords[i]
		pn, ok := c.panes[lc.PaneID]
		if !ok || lc.PaneID == "" || (lc.AgentSession != "" && pn.session() != "" && lc.AgentSession != pn.session()) ||
			(p.record.Cwd != "" && pn.Cwd != p.record.Cwd && pn.ForegroundCwd != p.record.Cwd) {
			continue
		}
		if recordSelected {
			if lc.PaneID == pane.PaneID {
				since = lc.PairSince
			}
			continue
		}
		if best == nil || lc.StateChangeSeq > best.StateChangeSeq {
			best, pane = lc, pn
		}
	}
	if !recordSelected && best != nil {
		since, tab = best.PairSince, best.TabID
	} else if pane.PaneID == "" {
		return Coordinator{State: "none", Session: c.sessionDetails(Pane{}, "", c.projectProfile(p.Slug, "coordinator"))}
	}
	if tab == "" {
		tab = pane.TabID
	}
	sub, _ := pane.Tokens["hp_sub"].(string)
	co := Coordinator{PaneID: pane.PaneID, TabID: tab, Agent: pane.Agent, LiveStatus: pane.AgentStatus, Activity: sub}
	co.RecordedAgent = p.record.Agent
	co.Images = coordImageTarget(c.cfg.Root, p.Slug, pane.Agent).support()
	co.Session = c.sessionDetails(pane, pane.Agent, c.projectProfile(p.Slug, "coordinator"))
	switch {
	case pane.Agent == "":
		co.State, co.AgentExited = "exited", true
		co.Resumable = resumable(p.record, c.projectProfile(p.Slug, "coordinator"))
	case c.showsPrompt(pane):
		co.State = "blocked"
	case strings.HasPrefix(sub, "needs you"):
		co.State = "waiting"
	case pane.AgentStatus == "working":
		co.State = "working"
	default:
		co.State = "idle"
	}
	co.NeedsYou = co.State == "blocked" || co.State == "waiting"
	if co.State == "blocked" {
		co.Prompt = c.prompts[pane.PaneID]
	}
	last := parseTime(since)
	if !last.IsZero() {
		co.StateSince = last.UTC().Format(time.RFC3339)
	}
	if v := c.lastTranscript(pane); v.After(last) {
		last = v
	}
	if !last.IsZero() {
		co.LastActivity = last.UTC().Format(time.RFC3339)
	}
	return co
}

// coordPane is the live coordinator pane of slug, if one is identified.
func (c *Collector) coordPane(slug string) (Coordinator, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.projects[slug]
	if p == nil {
		return Coordinator{}, false
	}
	co := c.coordinator(p)
	return co, co.PaneID != ""
}

var nameRe = regexp.MustCompile(`(?m)^name\s*=\s*"((?:[^"\\]|\\.)*)"`)
var goalRe = regexp.MustCompile(`(?m)^goal\s*=\s*"((?:[^"\\]|\\.)*)"`)
var maxParRe = regexp.MustCompile(`(?m)^max_parallel_threads\s*=\s*(\d+)`)

// readProjectMeta reads name, goal and max_parallel_threads (herdr-projects'
// default 10) from the TOML front matter.
func readProjectMeta(path string) (name, goal string, maxPar int) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", 10
	}
	s := string(b)
	if strings.HasPrefix(s, "+++") {
		if end := strings.Index(s[3:], "\n+++"); end >= 0 {
			s = s[3 : 3+end]
		}
	}
	unq := func(m []string) string {
		if m == nil {
			return ""
		}
		var v string
		if json.Unmarshal([]byte(`"`+m[1]+`"`), &v) == nil {
			return v
		}
		return m[1]
	}
	maxPar = 10
	if m := maxParRe.FindStringSubmatch(s); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			maxPar = n
		}
	}
	return unq(nameRe.FindStringSubmatch(s)), unq(goalRe.FindStringSubmatch(s)), maxPar
}

var ghRepoRe = regexp.MustCompile(`github\.com[:/]([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)

func ghRepo(origin string) string {
	if m := ghRepoRe.FindStringSubmatch(origin); m != nil {
		return m[1]
	}
	return ""
}

// refreshPRs asks gh only about repos that have an open thread with a branch
// and no recorded PR; herdr-projects already tracks the rest.
func (c *Collector) refreshPRs(ctx context.Context) {
	c.mu.Lock()
	repos := map[string]bool{}
	for _, p := range c.projects {
		for _, t := range p.threads {
			if t.Status != "resolved" && t.PR == "" && t.Branch != "" {
				if r := ghRepo(t.Origin); r != "" {
					repos[r] = true
				}
			}
		}
	}
	c.mu.Unlock()
	list := make([]string, 0, len(repos))
	for r := range repos {
		list = append(list, r)
	}
	sort.Strings(list)
	if len(list) > 15 {
		list = list[:15]
	}
	found := map[string]ghPR{}
	for _, r := range list {
		out, err := run(ctx, 30*time.Second, c.cfg.GH, "pr", "list", "--repo", r, "--state", "all", "--limit", "100", "--json", "number,url,state,headRefName")
		if err != nil {
			log.Printf("gh: %v", err)
			continue
		}
		var prs []ghPR
		if json.Unmarshal(out, &prs) != nil {
			continue
		}
		for _, pr := range prs {
			k := r + "#" + pr.HeadRefName
			if _, ok := found[k]; !ok { // gh lists newest first
				found[k] = pr
			}
		}
	}
	c.mu.Lock()
	for k, v := range found {
		c.prs[k] = v
	}
	c.prsChecked = true
	c.mu.Unlock()
}

// lastTranscript returns the mtime of the agent's session transcript, if any.
// Paths are cached so the trees are searched once per session id.
func (c *Collector) lastTranscript(p Pane) time.Time {
	if p.AgentSession == nil || p.AgentSession.Value == "" {
		return time.Time{}
	}
	id := p.AgentSession.Value
	if strings.ContainsAny(id, "/*?[\\") {
		return time.Time{}
	}
	hit, ok := c.transcript[id]
	if !ok || (hit.path == "" && time.Since(hit.checked) > 2*time.Minute) {
		hit = transcriptHit{path: c.findTranscript(p.AgentSession.Agent, id), checked: time.Now()}
		c.transcript[id] = hit
	}
	if hit.path == "" {
		return time.Time{}
	}
	st, err := os.Stat(hit.path)
	if err != nil {
		delete(c.transcript, id)
		return time.Time{}
	}
	return st.ModTime()
}

func (c *Collector) findTranscript(agent, id string) string {
	switch agent {
	case "claude":
		m, _ := filepath.Glob(filepath.Join(c.cfg.ClaudeDir, "*", id+".jsonl"))
		if len(m) > 0 {
			return m[0]
		}
	case "codex":
		// Look only in the last 60 day folders: YYYY/MM/DD.
		for d := 0; d < 60; d++ {
			day := time.Now().AddDate(0, 0, -d)
			m, _ := filepath.Glob(filepath.Join(c.cfg.CodexDir, day.Format("2006/01/02"), "*"+id+".jsonl"))
			if len(m) > 0 {
				return m[0]
			}
		}
		// Fixture or clock skew: one level deeper scan of known years.
		m, _ := filepath.Glob(filepath.Join(c.cfg.CodexDir, "*", "*", "*", "*"+id+".jsonl"))
		if len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

func dashState(t RawThread, live string) string {
	switch t.GroupToken {
	case "resolved":
		return "resolved"
	case "waiting-on-you":
		if live == "blocked" || t.Error != "" {
			return "blocked"
		}
		// Grouped while its pane showed a prompt, answered since (in the pane
		// or elsewhere): herdr-projects regroups it on its next list, the
		// strip need not wait for that. Its rule: an agent at work is not
		// waiting, whatever it last reported.
		selfWaiting := strings.EqualFold(t.Activity, "Waiting for you")
		if t.liveAtFetch == "blocked" && (live == "working" || (live == "idle" || live == "done") && !selfWaiting) {
			if live == "working" {
				return "working"
			}
			return "idle"
		}
		return "waiting"
	case "ready-for-review":
		return "review"
	case "landing":
		return "landing"
	case "working":
		return "working"
	}
	if t.Status == "resolved" {
		return "resolved"
	}
	return "idle"
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func (c *Collector) rebuild() {
	c.mu.Lock()
	snap := Snapshot{Build: c.cfg.Build, PRsChecked: c.prsChecked, Projects: []Project{}, Threads: []Thread{}, Errors: []string{}}
	now := time.Now()
	keep := map[string]bool{}
	if c.panesErr != "" {
		snap.Errors = append(snap.Errors, c.panesErr)
	}
	lo := c.leftovers()
	for _, slug := range c.order {
		p := c.projects[slug]
		if p == nil {
			continue
		}
		pr := p.Project
		pr.Error = p.listError
		pr.Coordinator = c.coordinator(p)
		pr.EventsSig = fmt.Sprintf("%s.%d", p.inboxSig, c.progressN[slug])
		if set := lo[slug]; set != nil {
			pr.Orphans = set.orphans
			pr.Leftovers, pr.LeftoverAgents = len(set.orphans), len(set.orphans)
			for _, ps := range set.threads {
				pr.Leftovers += len(ps)
				for _, l := range ps {
					if l.Agent != "" {
						pr.LeftoverAgents++
					}
				}
			}
		}
		for _, t := range p.threads {
			if t.Status == "resolved" {
				pr.Resolved++
			}
		}
		if p.listError != "" {
			snap.Errors = append(snap.Errors, p.listError)
		}
		snap.Projects = append(snap.Projects, pr)
		for _, t := range p.threads {
			pane, alive := c.panes[t.PaneID]
			live := ""
			if alive && t.Status != "resolved" {
				live = pane.AgentStatus
			}
			last := parseTime(t.Updated)
			for _, s := range []string{t.LastStateChange, t.LastReportChange, t.Created} {
				if v := parseTime(s); v.After(last) {
					last = v
				}
			}
			if alive {
				if v := c.lastTranscript(pane); v.After(last) {
					last = v
				}
			}
			th := Thread{
				Key: slug + "/" + t.ID, Project: slug, ID: t.ID, Title: t.Title,
				State: dashState(t, live), Group: t.Group, LiveStatus: live,
				Activity: t.Activity, Percent: t.Percent, Agent: t.Agent, Profile: t.Profile, Kind: t.Kind,
				PaneID: t.PaneID, TabID: t.TabID, PaneAlive: alive, Branch: t.Branch,
				PR: t.PR, PRState: t.PRState, Created: t.Created, Updated: t.Updated,
				Note: t.Note, Error: t.Error, Next: t.Next,
				Acked:     t.ReportHash != "" && t.ReportHash == t.AckedReportHash,
				hasReport: t.ReportHash != "",
				Images:    threadImageTarget(slug, t).support(),
			}
			profile := t.Profile
			if profile == "" {
				profile = c.projectProfile(slug, "thread")
			}
			sessionPane := pane
			if t.Status == "resolved" {
				sessionPane = Pane{}
			}
			th.Session = c.sessionDetails(sessionPane, t.Agent, profile)
			if th.Next == nil {
				th.Next = []string{}
			}
			if !last.IsZero() {
				th.LastActivity = last.UTC().Format(time.RFC3339)
			}
			keep[th.Key] = true
			if alive && t.Status != "resolved" {
				c.runOf(slug, t, pane, &th, now)
			}
			if th.PR == "" && t.Branch != "" {
				if g, ok := c.prs[ghRepo(t.Origin)+"#"+t.Branch]; ok {
					th.PR, th.PRState = g.URL, g.State
				}
			}
			th.Launch = launchOf(t, alive && pane.AgentStatus != "")
			th.AgentExited = alive && pane.Agent == "" && t.Status == "open" && th.Launch == nil
			if alive && t.Status != "resolved" {
				th.LiveAgent = pane.Agent
			}
			if alive && c.showsPrompt(pane) {
				th.Prompt = c.prompts[t.PaneID]
			}
			// A prompt on screen needs the user, whatever group herdr-projects
			// has the thread in yet.
			if th.Prompt != nil && th.State != "resolved" {
				th.State = "blocked"
			}
			// Resolved, but its agent still runs somewhere: not done yet.
			if set := lo[slug]; set != nil && t.Status == "resolved" && len(set.threads[t.ID]) > 0 {
				th.State, th.Leftover = "leftover", set.threads[t.ID]
			}
			switch th.State {
			case "waiting", "blocked", "review", "landing":
				th.NeedsYou = true
			}
			snap.Threads = append(snap.Threads, th)
		}
	}
	c.forgetRuns(keep)
	c.forgetProgress()
	// What runs in each pane, for the System strip's process rows.
	owners := make(map[string]paneOwner, len(c.panes))
	for id, pn := range c.panes {
		owners[id] = paneOwner{key: "pane:" + id, kind: "pane", agent: pn.Agent}
	}
	for _, pr := range snap.Projects {
		if id := pr.Coordinator.PaneID; id != "" {
			owners[id] = paneOwner{key: "hub:" + pr.Slug, kind: "coordinator", project: pr.Slug, agent: pr.Coordinator.Agent, exited: pr.Coordinator.AgentExited}
		}
	}
	for _, th := range snap.Threads {
		if th.PaneID != "" && th.State != "resolved" && th.State != "leftover" {
			owners[th.PaneID] = paneOwner{key: th.Key, kind: "thread", project: th.Project, thread: th.ID, agent: th.Agent, exited: th.AgentExited}
		}
	}
	// Leftovers last: a pane is a leftover only when no live owner claims it.
	for _, th := range snap.Threads {
		for _, l := range th.Leftover {
			owners[l.Pane] = paneOwner{key: th.Key, kind: "leftover", project: th.Project, thread: th.ID, agent: l.Agent}
		}
	}
	for _, pr := range snap.Projects {
		for _, l := range pr.Orphans {
			owners[l.Pane] = paneOwner{key: "pane:" + l.Pane, kind: "leftover", project: pr.Slug, agent: l.Agent}
		}
	}
	c.owners = owners
	c.frozenMarks(&snap)
	// Only what changed goes out (stream.go); nothing at all when nothing did.
	d, changed := c.diffStream(&snap)
	if changed || c.snap.GeneratedAt == "" {
		snap.GeneratedAt = nowRFC3339()
		c.snap = snap
	}
	if changed {
		d.GeneratedAt = c.snap.GeneratedAt
		c.publish(d)
	}
	c.snap.Version = c.stream.version
	c.mu.Unlock()
}

func (c *Collector) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.snap
	s.Build = c.cfg.Build // also before the first refresh
	return s
}

// Sub is one event-stream client: snapshots, and System frames while it
// is subscribed.
type Sub struct {
	Delta  chan streamMsg
	Resync chan struct{} // a delta was dropped: send a fresh snapshot
	System chan []byte
}

func newSub() *Sub {
	return &Sub{Delta: make(chan streamMsg, 16), Resync: make(chan struct{}, 1), System: make(chan []byte, 1)}
}

func (c *Collector) Unsubscribe(s *Sub) {
	c.mu.Lock()
	delete(c.subs, s)
	c.mu.Unlock()
}

// watched reports whether any page holds the stream open: pages close it
// while hidden, so /proc is read only while someone can see the numbers.
func (c *Collector) watched() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.subs) > 0 || len(c.memSubs) > 0
}

// MemSub is one open Memory map: it gets each new frame (only the newest
// matters; the handler diffs against what it sent).
type MemSub struct{ Frames chan *MemFrame }

func (c *Collector) SubscribeMem() *MemSub {
	s := &MemSub{Frames: make(chan *MemFrame, 1)}
	c.mu.Lock()
	c.memSubs[s] = struct{}{}
	c.mu.Unlock()
	return s
}

func (c *Collector) UnsubscribeMem(s *MemSub) {
	c.mu.Lock()
	delete(c.memSubs, s)
	if len(c.memSubs) == 0 {
		c.memLast = nil // stale once nobody watches
	}
	c.mu.Unlock()
}

func (c *Collector) memWatched() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.memSubs)
}

// SampleSystem reads /proc once and sends the frame to every stream if it
// changed, and the Memory map's frame to every open map. The read runs
// without c.mu.
func (c *Collector) SampleSystem() {
	c.mu.Lock()
	owners := c.owners
	detail := len(c.memSubs) > 0
	c.mu.Unlock()
	b, mf := c.sys.Sample(owners, detail)
	c.mu.Lock()
	defer c.mu.Unlock()
	if mf != nil {
		c.memLast = mf
		for s := range c.memSubs {
			select {
			case <-s.Frames:
			default:
			}
			select {
			case s.Frames <- mf:
			default:
			}
		}
	}
	if b == nil {
		return
	}
	for s := range c.subs {
		select {
		case <-s.System: // replace an unread older frame: only the newest matters
		default:
		}
		select {
		case s.System <- b:
		default:
		}
	}
}

// launchOf places a thread in herdr-projects' launch pipeline, nil once its
// agent has the brief (or it is resolved). herdr-projects starts every
// accepted thread at once (max_parallel_threads only warns), so the queue
// is threads being placed, waiting for the ticker to start the agent,
// retrying it, or failed.
func launchOf(t RawThread, agentRunning bool) *Launch {
	const maxAttempts = 3 // herdr-projects' MAX_LAUNCH_ATTEMPTS
	since := t.LastStateChange
	if since == "" {
		since = t.Created
	}
	l := &Launch{Since: since, Attempt: t.LaunchAttempts, MaxAttempts: maxAttempts, Error: t.Error}
	switch {
	case t.Status == "starting":
		l.Stage, l.Since = "placing", t.Created
	case t.Status == "failed":
		l.Stage = "failed"
	case t.Status != "open" || !t.PromptPending:
		return nil
	case t.BriefStuck:
		l.Stage = "stuck"
	case agentRunning:
		l.Stage = "briefing"
	case t.LaunchAttempts >= maxAttempts:
		l.Stage = "failed"
		if l.Error == "" {
			l.Error = fmt.Sprintf("agent did not start after %d tries", maxAttempts)
		}
	case t.LaunchAttempts > 0:
		l.Stage = "launching"
	default:
		l.Stage = "queued"
	}
	return l
}

// Launch is where a thread is between being accepted and having its brief.
type Launch struct {
	Stage       string `json:"stage"` // placing, queued, launching, briefing, stuck, failed
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"max_attempts"`
	Since       string `json:"since"` // when it entered the pipeline
	Error       string `json:"error,omitempty"`
}

// raw returns the raw thread record and whether its pane is alive.
func (c *Collector) raw(slug, id string) (RawThread, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.projects[slug]
	if p == nil {
		return RawThread{}, false, false
	}
	for _, t := range p.threads {
		if t.ID == id {
			_, alive := c.panes[t.PaneID]
			return t, alive, true
		}
	}
	return RawThread{}, false, false
}

// Kick asks the collector to refresh panes and threads soon (coalesced).
func (c *Collector) Kick() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// Burst makes screen streams of pane read fast for a while, so the reply
// to a prompt or key press shows up quickly.
func (c *Collector) Burst(pane string) {
	if pane == "" {
		return
	}
	c.mu.Lock()
	c.burst[pane] = time.Now().Add(15 * time.Second)
	c.mu.Unlock()
}

func (c *Collector) bursting(pane string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.burst[pane]
	if ok && time.Now().After(until) {
		delete(c.burst, pane)
		return false
	}
	return ok
}

// pane is pane as of the last poll, and whether herdr listed it.
func (c *Collector) pane(id string) (Pane, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.panes[id]
	return p, ok
}

func (c *Collector) liveStatus(pane string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.panes[pane].AgentStatus
}

func (c *Collector) hasProject(slug string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.projects[slug] != nil
}

const (
	// liveLines is what the live stream reads every few seconds: small, the
	// page merges it into its own longer buffer.
	liveLines = 60
	// maxHistory caps the lines one history read may ask for.
	maxHistory = 2000
	// herdrReadMax is the most lines one `herdr pane read` returns (herdr
	// 0.9.3), whatever --lines asks for.
	herdrReadMax = 1000
	// historyAge is how long a history read is reused, for any request of
	// at most as many lines.
	historyAge = 5 * time.Second
)

// lockPane serializes reads of one pane, so concurrent viewers wait for
// one read and reuse it instead of each running their own.
func (c *Collector) lockPane(pane string) func() {
	c.mu.Lock()
	l := c.paneLocks[pane]
	if l == nil {
		l = &sync.Mutex{}
		c.paneLocks[pane] = l
	}
	c.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// cachedLines returns the hit for pane in m if it is younger than maxAge
// and holds at least lines lines (0: any).
func (c *Collector) cachedLines(m map[string]screenHit, pane string, maxAge time.Duration, lines int) (screenHit, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h, ok := m[pane]
	if !ok || time.Since(h.at) >= maxAge || h.lines < lines {
		return screenHit{}, false
	}
	return h, true
}

func (c *Collector) store(m map[string]screenHit, pane string, h screenHit) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m[pane] = h
	for k, h := range m {
		if time.Since(h.at) > time.Minute {
			delete(m, k)
		}
	}
	for k := range c.paneLocks {
		if _, a := c.screens[k]; !a {
			if _, b := c.history[k]; !b {
				delete(c.paneLocks, k)
			}
		}
	}
}

// readPaneANSI reads the newest lines of a pane with their escapes: the
// prompt parser needs colours to see a highlight drawn only as a background
// (opencode), and screen boxes render them; the plain text is stripped from
// the same read. "recent", not "visible": visible is the pane's viewport,
// which misses the newest lines whenever someone scrolled the pane up in
// herdr. An agent on the alternate screen (Codex) has no "recent" lines at
// all, so a blank read falls back to the screen herdr's own detection sees.
func (c *Collector) readPaneANSI(ctx context.Context, pane string, lines int) string {
	read := func(src string) string {
		out, err := run(ctx, 4*time.Second, c.cfg.Herdr, "pane", "read", pane, "--source", src, "--lines", strconv.Itoa(lines), "--format", "ansi")
		if err != nil {
			return ""
		}
		return strings.ReplaceAll(string(out), "\r", "")
	}
	raw := read("recent")
	if strings.TrimSpace(stripANSI(raw)) == "" {
		raw = read("detection")
	}
	return raw
}

// Screen reads the newest lines of a pane, reusing a read younger than
// maxAge so several viewers cost one read. It returns the plain text and
// the raw text with escapes.
func (c *Collector) Screen(ctx context.Context, pane string, maxAge time.Duration) (string, string) {
	if h, ok := c.cachedHit(c.screens, pane, maxAge); ok {
		return h.text, h.raw
	}
	defer c.lockPane(pane)()
	if h, ok := c.cachedHit(c.screens, pane, maxAge); ok {
		return h.text, h.raw
	}
	raw := c.readPaneANSI(ctx, pane, liveLines)
	text := stripANSI(raw)
	if ctx.Err() == nil { // a cancelled read is not the pane's screen
		c.store(c.screens, pane, screenHit{text: text, raw: raw, at: time.Now()})
	}
	return text, raw
}

func (c *Collector) cachedHit(m map[string]screenHit, pane string, maxAge time.Duration) (screenHit, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h, ok := m[pane]
	return h, ok && time.Since(h.at) < maxAge
}

// showsPrompt: herdr says the pane is blocked, or it showed a prompt at the
// last reading and is not at work. With text typed into a question's field
// herdr reports Claude Code as done, not blocked (seen live): the prompt is
// still there. It goes on the first reading that finds none. Called with
// c.mu held.
func (c *Collector) showsPrompt(pn Pane) bool {
	return pn.AgentStatus == "blocked" || c.prompts[pn.PaneID] != nil && pn.AgentStatus != "working" && pn.AgentStatus != ""
}

// promptPanes are the panes worth parsing: blocked thread panes and
// blocked coordinator panes (see showsPrompt). Nothing else is read.
func (c *Collector) promptPanes() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	want := map[string]string{}
	for _, p := range c.projects {
		for _, t := range p.threads {
			if pn, ok := c.panes[t.PaneID]; ok && t.Status != "resolved" && c.showsPrompt(pn) {
				want[t.PaneID] = pn.Agent
			}
		}
		if co := c.coordinator(p); co.State == "blocked" {
			want[co.PaneID] = co.Agent
		}
	}
	return want
}

// refreshPrompts parses the screen of each blocked pane (one small read,
// shared with open screen streams) and forgets panes no longer blocked.
func (c *Collector) refreshPrompts(ctx context.Context) {
	want := c.promptPanes()
	got := map[string]*Prompt{}
	for pane, agent := range want {
		_, raw := c.Screen(ctx, pane, max(time.Second, c.cfg.Poll/2))
		if p := c.longPrompt(ctx, pane, agent, ParsePrompt(raw, agent)); p != nil {
			got[pane] = p
		}
	}
	c.mu.Lock()
	c.prompts = got
	c.mu.Unlock()
}

// promptsDone hands the new prompts to Night mode, which answers in its
// own goroutine (a tick already running is skipped).
func (c *Collector) promptsDone() {
	c.mu.Lock()
	f := c.onPrompts
	c.mu.Unlock()
	if f != nil {
		go f()
	}
}

// FreshPrompt reads pane now (no cache) and parses its prompt: what an
// answer is checked against right before keys are sent.
func (c *Collector) FreshPrompt(ctx context.Context, pane, agent string) *Prompt {
	defer c.lockPane(pane)()
	raw := c.readPaneANSI(ctx, pane, liveLines)
	if ctx.Err() == nil {
		c.store(c.screens, pane, screenHit{text: stripANSI(raw), raw: raw, at: time.Now()})
	}
	return c.longPrompt(ctx, pane, agent, ParsePrompt(raw, agent))
}

// planLines is how far up a plan approval is read: the plan sits above
// the menu and runs longer than the live read.
const planLines = 200

// longPrompt re-reads a plan approval with its whole plan. The poll and the
// check before an answer both go through here, so their sigs agree.
func (c *Collector) longPrompt(ctx context.Context, pane, agent string, p *Prompt) *Prompt {
	if p == nil || p.Kind != "plan" {
		return p
	}
	if q := ParsePrompt(c.readPaneANSI(ctx, pane, planLines), agent); q != nil && q.Kind == "plan" {
		return q
	}
	return p
}

func (c *Collector) paneSession(pane string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.panes[pane].session()
}

// promptOf is the prompt last parsed from pane's screen.
func (c *Collector) promptOf(pane string) *Prompt {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prompts[pane]
}

func (c *Collector) paneAgent(pane string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.panes[pane].Agent
}

// History reads the last n lines of a pane (n capped at maxHistory) for a
// reader scrolling up, with escapes if ansi. A recent read of at least n
// lines is reused, whichever format it was asked in: one read keeps both.
func (c *Collector) History(ctx context.Context, pane string, n int, ansi bool) string {
	n = max(1, min(n, maxHistory))
	// A history read older than the pane's newest live read may show a
	// screen from before a redraw or a burst: it is read again.
	fresh := func() (screenHit, bool) {
		h, ok := c.cachedLines(c.history, pane, historyAge, n)
		if ok {
			c.mu.Lock()
			if s, seen := c.screens[pane]; seen && s.at.After(h.at) {
				ok = false
			}
			c.mu.Unlock()
		}
		return h, ok
	}
	h, ok := fresh()
	if !ok {
		unlock := c.lockPane(pane)
		if h, ok = fresh(); !ok {
			raw := c.readPaneANSI(ctx, pane, n)
			h = screenHit{text: stripANSI(raw), raw: raw, lines: n, at: time.Now()}
			// A read cut short by the asker leaving is not the pane's
			// history: the next asker would get it blank.
			if ctx.Err() == nil {
				c.store(c.history, pane, h)
			}
		}
		unlock()
	}
	if ansi {
		return lastLinesANSI(h.raw, n)
	}
	return lastLines(h.text, n)
}

// lastLines is the last n lines of s, trailing blank lines dropped.
func lastLines(s string, n int) string {
	s = strings.TrimRight(s, " \t\r\n")
	if s == "" {
		return ""
	}
	ls := strings.Split(s, "\n")
	return strings.Join(ls[max(0, len(ls)-n):], "\n")
}

// lastLinesANSI is lastLines of text with escapes: a line is blank when
// nothing but escapes and spaces are on it.
func lastLinesANSI(s string, n int) string {
	ls := strings.Split(s, "\n")
	for len(ls) > 0 && strings.TrimSpace(stripANSI(ls[len(ls)-1])) == "" {
		ls = ls[:len(ls)-1]
	}
	return strings.Join(ls[max(0, len(ls)-n):], "\n")
}

// paneCols is a pane's width in columns from herdr's layout of its tab, 0
// if unknown. Asked at most once a minute per pane, and only for screens
// shown with their escapes.
func (c *Collector) paneCols(ctx context.Context, pane string) int {
	c.mu.Lock()
	h, ok := c.cols[pane]
	c.mu.Unlock()
	if ok && time.Since(h.at) < colsAge {
		return h.cols
	}
	cols := 0
	if out, err := run(ctx, 3*time.Second, c.cfg.Herdr, "pane", "layout", "--pane", pane); err == nil {
		var doc struct {
			Result struct {
				Layout struct {
					Panes []struct {
						ID   string `json:"pane_id"`
						Rect struct {
							Width int `json:"width"`
						} `json:"rect"`
					} `json:"panes"`
				} `json:"layout"`
			} `json:"result"`
		}
		if json.Unmarshal(out, &doc) == nil {
			for _, p := range doc.Result.Layout.Panes {
				if p.ID == pane && p.Rect.Width > 0 && p.Rect.Width < 2000 {
					cols = p.Rect.Width
				}
			}
		}
	}
	c.mu.Lock()
	c.cols[pane] = colsHit{cols: cols, at: time.Now()}
	for k, h := range c.cols {
		if time.Since(h.at) > 5*colsAge {
			delete(c.cols, k)
		}
	}
	c.mu.Unlock()
	return cols
}

const colsAge = time.Minute

type colsHit struct {
	cols int
	at   time.Time
}

// ansiRe matches the escapes in a pane read: CSI (SGR in either the ; or
// the : form), strings (OSC titles and links, DCS, APC, PM, SOS) and the
// short ESC sequences.
var ansiRe = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b[\]P_^X][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()*+#%].|\x1b[^\[\]P_^X()*+#%]|\r`)

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, "") }
