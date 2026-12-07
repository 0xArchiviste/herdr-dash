package main

// Decisions inbox: a read-only list, across projects, of what the user
// still has to give direction on. The source is each project's coordinator
// conversation only (its native transcript, else its pane's history): the
// user's replies are in it, so answered items drop out on their own.
//
// Rolling recompute: when a coordinator's conversation changes and then
// stays quiet for --decisions-quiet, and no sooner than --decisions-every
// after the project's last call, its recent turns (bounded by tokens) and
// the previous list go to a local OpenAI-compatible model (the opencode
// provider of --decisions-profile, else --decisions-url; endpoint and key
// are read from the opencode config at run time and never logged or
// served). With neither, the inbox is off. The
// model returns the current open decisions; Dash validates them (an item
// must cite a message of the input), keeps IDs stable (the model's echo of
// a previous id, else normalised question plus source message), and diffs
// against the previous list: what is gone is closed, with the model's
// reason or a plain one. Frozen projects are skipped. One or two calls at a
// time; a failed call keeps the last list and marks it stale.
//
// Everything stays local: the state file (--decisions-state, 0600) and the
// one endpoint. No Claude or Codex quota is used.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pelletier/go-toml/v2"
)

type DecisionsConfig struct {
	Mode    string        // "on" or "off"
	State   string        // the state file; "off" keeps it in memory
	Profile string        // herdr-projects profile whose opencode provider/model is used
	URL     string        // explicit OpenAI-compatible base URL (…/v1), overrides Profile
	Model   string        // explicit model id, with URL
	KeyEnv  string        // with URL: the environment variable holding the key
	Quiet   time.Duration // debounce: a conversation quiet this long
	Every   time.Duration // at most one call per project this often
	Workers int           // calls at once
	Tokens  int           // input budget, roughly (4 characters a token)
	Timeout time.Duration // one call
}

const (
	decClosedKeep = 24 * time.Hour
	decClosedMax  = 40
	decMsgMax     = 8000 // characters of one message sent
	decTailBytes  = 12 << 20
)

type DecisionSource struct {
	Ref     string `json:"ref"`
	Key     string `json:"key"`
	TS      string `json:"ts,omitempty"`
	Role    string `json:"role"` // coordinator, user, screen
	Quote   string `json:"quote"`
	Excerpt string `json:"excerpt"`
}

type Decision struct {
	ID        string         `json:"id"`
	Project   string         `json:"project"`
	Question  string         `json:"question"`
	Options   []string       `json:"options"`
	Default   string         `json:"default"`
	Source    DecisionSource `json:"source"`
	FirstSeen string         `json:"first_seen"`
	LastSeen  string         `json:"last_seen"`
	ClosedAt  string         `json:"closed_at,omitempty"`
	Reason    string         `json:"reason,omitempty"`
}

type decProject struct {
	Open       []Decision `json:"open"`
	Closed     []Decision `json:"closed"`
	Updated    string     `json:"updated,omitempty"`     // last successful recompute
	StaleSince string     `json:"stale_since,omitempty"` // first failure since the last success
	Error      string     `json:"error,omitempty"`
	Source     string     `json:"source,omitempty"` // transcript, opencode, screen
	Sig        string     `json:"sig,omitempty"`    // the conversation the list was made from
}

type decState struct {
	Version  int                    `json:"version"`
	Projects map[string]*decProject `json:"projects"`
}

// decSched is a project's scheduling, in memory.
type decSched struct {
	sig       string
	changedAt time.Time
	checked   time.Time // opencode and screen sources: when sig was read
	lastRun   time.Time
	running   bool
	pending   string // a signature seen and not yet recomputed ("screen?": read on the run)
}

type Decisions struct {
	cfg  Config
	dc   DecisionsConfig
	col  *Collector
	now  func() time.Time
	http *http.Client

	mu        sync.Mutex
	st        decState
	sched     map[string]*decSched
	endpoint  string // ok, down, unconfigured, unknown
	epReason  string
	downUntil time.Time
	model     string
	sem       chan struct{}
}

// DecisionsPath is where the state is kept by default.
func DecisionsPath(getenv func(string) string, home string) string {
	base := getenv("XDG_STATE_HOME")
	if base == "" {
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "herdr-dash", "decisions.json")
}

func NewDecisions(cfg Config, col *Collector) *Decisions {
	dc := cfg.Decisions
	if dc.Quiet <= 0 {
		dc.Quiet = time.Minute
	}
	if dc.Every <= 0 {
		dc.Every = 5 * time.Minute
	}
	dc.Workers = min(max(dc.Workers, 1), 2)
	if dc.Tokens <= 0 {
		dc.Tokens = 30000
	}
	if dc.Timeout <= 0 {
		dc.Timeout = 3 * time.Minute
	}
	d := &Decisions{cfg: cfg, dc: dc, col: col, now: time.Now, http: &http.Client{Timeout: dc.Timeout},
		st: decState{Version: 1, Projects: map[string]*decProject{}}, sched: map[string]*decSched{}, endpoint: "unknown", sem: make(chan struct{}, dc.Workers)}
	if d.persistent() {
		if b, err := os.ReadFile(dc.State); err == nil {
			var s decState
			if err := json.Unmarshal(b, &s); err != nil {
				log.Printf("decisions: %s: %v; starting empty", dc.State, err)
			} else if s.Projects != nil {
				d.st = s
			}
		}
	}
	// A restart does not recompute a conversation the list was made from.
	for slug, p := range d.st.Projects {
		d.sched[slug] = &decSched{sig: p.Sig}
		if t, err := time.Parse(time.RFC3339, p.Updated); err == nil {
			d.sched[slug].lastRun = t
		}
	}
	return d
}

func (d *Decisions) persistent() bool { return d.dc.State != "" && d.dc.State != "off" }
func (d *Decisions) enabled() bool {
	return d.dc.Mode == "on" && (d.dc.Profile != "" || d.dc.URL != "")
}

// save writes the state. d.mu held.
func (d *Decisions) save() {
	if !d.persistent() {
		return
	}
	b, _ := json.MarshalIndent(d.st, "", " ")
	if err := writeAtomic(d.dc.State, append(b, '\n')); err != nil {
		log.Printf("decisions: save: %v", err)
	}
}

// ---------------------------------------------------------------- endpoint

type llmEndpoint struct {
	base, key, model string
}

// resolve finds the endpoint: an explicit --decisions-url, else the profile's
// opencode provider (baseURL and apiKey, {env:}/{file:} resolved as opencode
// does). The key is only ever put in the Authorization header.
func (d *Decisions) resolve() (llmEndpoint, error) {
	if d.dc.URL != "" {
		e := llmEndpoint{base: strings.TrimRight(d.dc.URL, "/"), model: d.dc.Model}
		if d.dc.KeyEnv != "" {
			e.key = os.Getenv(d.dc.KeyEnv)
		}
		if e.model == "" {
			return e, errors.New("--decisions-url needs --decisions-model")
		}
		return e, nil
	}
	b, err := os.ReadFile(d.cfg.SessionProfiles)
	if err != nil {
		return llmEndpoint{}, fmt.Errorf("no herdr-projects profile config")
	}
	var pc profileConfig
	if err := toml.Unmarshal(b, &pc); err != nil {
		return llmEndpoint{}, fmt.Errorf("profile config: %v", err)
	}
	pr, ok := pc.Profiles[d.dc.Profile]
	if !ok {
		return llmEndpoint{}, fmt.Errorf("no profile %q", d.dc.Profile)
	}
	provider, model, ok := strings.Cut(pr.Model, "/")
	if pr.Agent != "opencode" || !ok {
		return llmEndpoint{}, fmt.Errorf("profile %q is not an opencode provider/model", d.dc.Profile)
	}
	ou := &opencodeUsage{u: &Usage{cfg: d.cfg.Usage}}
	cfg, cfgPath, ok := ou.config()
	if !ok {
		return llmEndpoint{}, errors.New("no opencode config")
	}
	var providers map[string]opencodeProvider
	json.Unmarshal(cfg["provider"], &providers)
	p, ok := providers[provider]
	if !ok || p.Options.BaseURL == "" {
		return llmEndpoint{}, fmt.Errorf("opencode provider %q has no baseURL", provider)
	}
	return llmEndpoint{base: strings.TrimRight(p.Options.BaseURL, "/"), key: ou.key(provider, p.Options.APIKey, cfgPath), model: model}, nil
}

// ---------------------------------------------------------------- sources

type decMsg struct {
	Key, TS, Role, Text string // Role: user, coordinator, screen
	Ref                 string
}

// decTarget is one project as the scheduler sees it.
type decTarget struct {
	slug, name    string
	frozen        bool
	pane, agent   string
	session, path string
	agentSession  string
}

func (c *Collector) decisionTargets() []decTarget {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []decTarget
	for _, p := range c.snap.Projects {
		t := decTarget{slug: p.Slug, name: p.Name, frozen: p.Frozen != nil, pane: p.Coordinator.PaneID, agent: p.Coordinator.Agent}
		if pn, ok := c.panes[t.pane]; ok && t.pane != "" {
			t.session = pn.session()
			if pn.AgentSession != nil {
				t.agentSession = pn.AgentSession.Agent
			}
			if t.session != "" && (t.agentSession == "claude" || t.agentSession == "codex") {
				c.lastTranscript(pn)
				t.path = c.transcript[t.session].path
			}
		}
		out = append(out, t)
	}
	return out
}

var tagOnlyRe = regexp.MustCompile(`^<[a-z][a-z0-9_-]*>`)

// skipUser: harness-injected user turns (environment, commands, reminders).
func skipUser(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || tagOnlyRe.MatchString(s) || strings.HasPrefix(s, "# AGENTS.md") ||
		strings.HasPrefix(s, "This session is being continued from a previous conversation")
}

// parseTranscript reads the text turns of a Claude Code or Codex
// transcript: user and assistant text, no tool calls, tool output or
// thinking.
func parseTranscript(r io.Reader, agent string) []decMsg {
	var out []decMsg
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		var e struct {
			Type        string `json:"type"`
			UUID        string `json:"uuid"`
			Timestamp   string `json:"timestamp"`
			IsMeta      bool   `json:"isMeta"`
			IsSummary   bool   `json:"isCompactSummary"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Payload struct {
				Type    string `json:"type"`
				Role    string `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		var role, text, key string
		switch agent {
		case "claude":
			if (e.Type != "user" && e.Type != "assistant") || e.IsMeta || e.IsSidechain || e.IsSummary {
				continue
			}
			var s string
			if json.Unmarshal(e.Message.Content, &s) != nil {
				var blocks []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				json.Unmarshal(e.Message.Content, &blocks)
				var parts []string
				for _, b := range blocks {
					if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
						parts = append(parts, b.Text)
					}
				}
				s = strings.Join(parts, "\n\n")
			}
			role, text, key = e.Type, s, e.UUID
		case "codex":
			if e.Type != "response_item" || e.Payload.Type != "message" || (e.Payload.Role != "user" && e.Payload.Role != "assistant") {
				continue
			}
			var parts []string
			for _, c := range e.Payload.Content {
				if (c.Type == "input_text" || c.Type == "output_text" || c.Type == "text") && strings.TrimSpace(c.Text) != "" {
					parts = append(parts, c.Text)
				}
			}
			role, text = e.Payload.Role, strings.Join(parts, "\n\n")
		}
		if strings.TrimSpace(text) == "" || (role == "user" && skipUser(text)) {
			continue
		}
		if key == "" {
			key = "k" + shortHash(e.Timestamp+"|"+role+"|"+text)
		}
		if role == "assistant" {
			role = "coordinator"
		}
		out = append(out, decMsg{Key: key, TS: e.Timestamp, Role: role, Text: text})
	}
	return out
}

// readTail reads the end of a transcript: whole lines only.
func readTail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	from := max(int64(0), st.Size()-n)
	f.Seek(from, io.SeekStart)
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if from > 0 {
		b = b[bytes.IndexByte(b, '\n')+1:]
	}
	return b, nil
}

func (d *Decisions) opencodeMsgs(ctx context.Context, id string) ([]decMsg, error) {
	if d.cfg.OpencodeDB == "" {
		return nil, errors.New("no opencode database")
	}
	q := `SELECT json_object('id',m.id,'role',json_extract(m.data,'$.role'),'t',m.time_created,'text',(SELECT group_concat(json_extract(p.data,'$.text'),char(10)) FROM part p WHERE p.message_id=m.id AND json_extract(p.data,'$.type')='text' AND coalesce(json_extract(p.data,'$.synthetic'),0)=0)) FROM message m WHERE m.session_id='` +
		strings.ReplaceAll(id, "'", "''") + `' ORDER BY m.time_created DESC LIMIT 400;`
	out, err := run(ctx, 10*time.Second, "sqlite3", "-readonly", d.cfg.OpencodeDB, q)
	if err != nil {
		return nil, err
	}
	var msgs []decMsg
	for _, line := range strings.Split(string(out), "\n") {
		var m struct {
			ID, Role, Text string
			T              int64
		}
		if json.Unmarshal([]byte(line), &m) != nil || strings.TrimSpace(m.Text) == "" || (m.Role != "user" && m.Role != "assistant") {
			continue
		}
		role := "coordinator"
		if m.Role == "user" {
			if skipUser(m.Text) {
				continue
			}
			role = "user"
		}
		msgs = append(msgs, decMsg{Key: m.ID, TS: time.UnixMilli(m.T).UTC().Format(time.RFC3339), Role: role, Text: m.Text})
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

func (d *Decisions) opencodeSig(ctx context.Context, id string) string {
	if d.cfg.OpencodeDB == "" {
		return ""
	}
	q := `SELECT count(*)||':'||coalesce(max(time_updated),0) FROM message WHERE session_id='` + strings.ReplaceAll(id, "'", "''") + `';`
	out, err := run(ctx, 5*time.Second, "sqlite3", "-readonly", d.cfg.OpencodeDB, q)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// screenMsgs splits a pane's history into paragraphs: the fallback when no
// transcript is known. Roles are unknown ("screen").
func screenMsgs(text string) []decMsg {
	var out []decMsg
	var cur []string
	flush := func() {
		s := strings.TrimSpace(strings.Join(cur, "\n"))
		cur = nil
		if s != "" {
			out = append(out, decMsg{Key: "s" + shortHash(s), Role: "screen", Text: s})
		}
	}
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == "" {
			flush()
			continue
		}
		cur = append(cur, strings.TrimRight(l, " "))
		if len(cur) >= 40 {
			flush()
		}
	}
	flush()
	return out
}

// conversation reads a target's messages and a signature of them.
func (d *Decisions) conversation(ctx context.Context, t decTarget, withText bool) (msgs []decMsg, sig, kind string, err error) {
	switch {
	case t.path != "":
		st, err := os.Stat(t.path)
		if err != nil {
			return nil, "", "transcript", err
		}
		sig = fmt.Sprintf("t:%s:%d:%d", filepath.Base(t.path), st.Size(), st.ModTime().UnixNano())
		if !withText {
			return nil, sig, "transcript", nil
		}
		b, err := readTail(t.path, decTailBytes)
		if err != nil {
			return nil, sig, "transcript", err
		}
		return parseTranscript(bytes.NewReader(b), t.agentSession), sig, "transcript", nil
	case t.agentSession == "opencode" && t.session != "" && !strings.ContainsAny(t.session, "/\\*?['"):
		sig = "o:" + d.opencodeSig(ctx, t.session)
		if !withText {
			return nil, sig, "opencode", nil
		}
		msgs, err := d.opencodeMsgs(ctx, t.session)
		return msgs, sig, "opencode", err
	case t.pane != "":
		h := d.col.History(ctx, t.pane, 600, false)
		msgs := screenMsgs(stripANSI(h))
		var keys []string
		for _, m := range msgs {
			keys = append(keys, m.Key)
		}
		return msgs, "s:" + shortHash(strings.Join(keys, ",")), "screen", nil
	}
	return nil, "", "", errors.New("no coordinator conversation")
}

// window takes the newest messages within the budget, oldest first, and
// numbers them m1…mN.
func window(msgs []decMsg, budgetChars int) []decMsg {
	var out []decMsg
	used := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if len(m.Text) > decMsgMax {
			m.Text = m.Text[:decMsgMax*3/4] + "\n[…]\n" + m.Text[len(m.Text)-decMsgMax/4:]
		}
		if used+len(m.Text) > budgetChars && len(out) > 0 {
			break
		}
		used += len(m.Text)
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	for i := range out {
		out[i].Ref = fmt.Sprintf("m%d", i+1)
	}
	return out
}

// ---------------------------------------------------------------- the call

const decSystem = `You read the recent conversation between a user and the coordinator agent of one software project, and list the decisions the user still has to make.

A decision is open when the coordinator asked the user for direction, approval, a choice or missing information (explicitly, or by proposing something that waits on the user's OK, e.g. "Want me to merge it?", "Should I…?", "Tell me which…", "Next: confirm X") and neither of these happened later in the conversation:
- the user answered it (any reply that addresses it counts: "yes", "do it", "defaults", "go ahead", "no", "yes to all", a choice, or an instruction that makes it moot);
- the coordinator settled it itself, said it no longer matters, or did it.

Not decisions: status reports, things the coordinator says it will do on its own, questions it asks itself, questions to other agents or threads, and automatic notifications (for example lines starting with "[hp inbox]"), which are never user replies.

Messages are in <message ref="…" role="user|coordinator|screen"> tags, oldest first. "screen" is a terminal copy where roles are unknown: user input there usually follows a prompt sign.

The <previous> list is what you returned last time. For each item there that is still open, keep its id. For each one that is no longer open, add it to "closed" with a short reason of at most 8 words, such as "you answered: defaults", "you chose Postgres", "coordinator dropped it", "coordinator did it".

For each open decision give:
- id: the previous id if it is the same decision, else "";
- question: one line, at most 20 words, phrased as a question to the user;
- options: the choices the coordinator offered (short), else [];
- default: the option the coordinator recommended or would take, else "";
- source_ref: the ref of the message that asked it most recently;
- quote: a short verbatim excerpt (5 to 12 words) from that message where it is asked, copied exactly.

Merge duplicates. Do not invent decisions. Return only JSON.`

var decSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["decisions","closed"],"properties":{
"decisions":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["id","question","options","default","source_ref","quote"],"properties":{"id":{"type":"string"},"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"}},"default":{"type":"string"},"source_ref":{"type":"string"},"quote":{"type":"string"}}}},
"closed":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["id","reason"],"properties":{"id":{"type":"string"},"reason":{"type":"string"}}}}}}`)

type llmItem struct {
	ID        string   `json:"id"`
	Question  string   `json:"question"`
	Options   []string `json:"options"`
	Default   string   `json:"default"`
	SourceRef string   `json:"source_ref"`
	Quote     string   `json:"quote"`
}
type llmAnswer struct {
	Decisions []llmItem `json:"decisions"`
	Closed    []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	} `json:"closed"`
}

func decPrompt(slug, name string, now time.Time, prev []Decision, msgs []decMsg) string {
	type pv struct {
		ID       string   `json:"id"`
		Question string   `json:"question"`
		Options  []string `json:"options"`
		Default  string   `json:"default"`
	}
	ps := []pv{}
	for _, p := range prev {
		ps = append(ps, pv{p.ID, p.Question, p.Options, p.Default})
	}
	pj, _ := json.Marshal(ps)
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s (%s)\nNow: %s\n\n<previous>\n%s\n</previous>\n\n<conversation>\n", slug, name, now.UTC().Format(time.RFC3339), pj)
	for _, m := range msgs {
		fmt.Fprintf(&b, "<message ref=\"%s\" role=\"%s\" time=\"%s\">\n%s\n</message>\n", m.Ref, m.Role, m.TS, strings.TrimSpace(m.Text))
	}
	b.WriteString("</conversation>\n\nReturn the JSON object: {\"decisions\": [...], \"closed\": [...]}.")
	return b.String()
}

var thinkRe = regexp.MustCompile(`(?s)<think>.*?</think>`)

func parseAnswer(content string) (llmAnswer, error) {
	s := thinkRe.ReplaceAllString(content, "")
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	var a llmAnswer
	if i < 0 || j < i {
		return a, errors.New("no JSON object in the answer")
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), &a); err != nil {
		return a, fmt.Errorf("answer is not the JSON asked for: %v", err)
	}
	return a, nil
}

// call asks the model. The key goes in the header only; errors never carry it.
func (d *Decisions) call(ctx context.Context, ep llmEndpoint, user string) (llmAnswer, error) {
	body := map[string]any{
		"model":       ep.model,
		"temperature": 0,
		"max_tokens":  4000,
		"messages":    []map[string]string{{"role": "system", "content": decSystem}, {"role": "user", "content": user}},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{
			"name": "open_decisions", "strict": true, "schema": decSchema}},
	}
	post := func(body map[string]any) (int, []byte, error) {
		b, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.base+"/chat/completions", bytes.NewReader(b))
		if err != nil {
			return 0, nil, errors.New("bad endpoint URL")
		}
		req.Header.Set("Content-Type", "application/json")
		if ep.key != "" {
			req.Header.Set("Authorization", "Bearer "+ep.key)
		}
		resp, err := d.http.Do(req)
		if err != nil {
			var ue interface{ Timeout() bool }
			if errors.As(err, &ue) && ue.Timeout() {
				return 0, nil, errors.New("endpoint timed out")
			}
			return 0, nil, errors.New("endpoint unavailable")
		}
		defer resp.Body.Close()
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return resp.StatusCode, rb, nil
	}
	code, rb, err := post(body)
	if err == nil && code == http.StatusBadRequest && bytes.Contains(bytes.ToLower(rb), []byte("response_format")) {
		delete(body, "response_format") // a server without structured output: the prompt asks for JSON too
		code, rb, err = post(body)
	}
	if err != nil {
		return llmAnswer{}, err
	}
	if code != http.StatusOK {
		return llmAnswer{}, fmt.Errorf("endpoint answered HTTP %d", code)
	}
	var r struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(rb, &r) != nil || len(r.Choices) == 0 {
		return llmAnswer{}, errors.New("endpoint answer has no choices")
	}
	return parseAnswer(r.Choices[0].Message.Content)
}

// ---------------------------------------------------------------- merge

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func normQ(s string) string {
	return strings.TrimSpace(nonWord.ReplaceAllString(strings.ToLower(s), " "))
}

func shortHash(s string) string {
	h := fnv.New64a()
	h.Write([]byte(s))
	return fmt.Sprintf("%016x", h.Sum64())[:12]
}

func decID(question, sourceKey string) string { return "d-" + shortHash(normQ(question)+"|"+sourceKey) }

func wordsOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(normQ(s)) {
		m[w] = true
	}
	return m
}

// similar: word overlap (Jaccard) of two questions.
func similar(a, b string) float64 {
	wa, wb := wordsOf(a), wordsOf(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	n := 0
	for w := range wa {
		if wb[w] {
			n++
		}
	}
	return float64(n) / float64(len(wa)+len(wb)-n)
}

var mdRe = regexp.MustCompile("[*`_#>]+")

// quoteIn returns q as it appears in text (whitespace-insensitive, case
// folded), or a fallback: the start of the message's first line.
func quoteIn(text, q string) string {
	flat := strings.Join(strings.Fields(text), " ")
	q = strings.Join(strings.Fields(strings.Trim(q, `"“”' `)), " ")
	if q != "" {
		if i := strings.Index(strings.ToLower(flat), strings.ToLower(q)); i >= 0 {
			return flat[i : i+len(q)]
		}
		if p := strings.Join(strings.Fields(mdRe.ReplaceAllString(q, "")), " "); p != "" {
			plain := strings.Join(strings.Fields(mdRe.ReplaceAllString(text, "")), " ")
			if i := strings.Index(strings.ToLower(plain), strings.ToLower(p)); i >= 0 {
				return plain[i : i+len(p)]
			}
		}
	}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimFunc(mdRe.ReplaceAllString(l, ""), func(r rune) bool { return unicode.IsSpace(r) || r == '-' || r == '•' })
		if l != "" {
			return clip(l, 60)
		}
	}
	return ""
}

// excerpt: up to n characters of text around q.
func excerpt(text, q string, n int) string {
	flat := strings.Join(strings.Fields(text), " ")
	i := strings.Index(flat, q)
	if i < 0 || len(flat) <= n {
		return clip(flat, n)
	}
	from := max(0, i-n/3)
	to := min(len(flat), from+n)
	s := flat[from:to]
	for from > 0 && len(s) > 0 && !utf8Start(s[0]) {
		s = s[1:]
	}
	for len(s) > 0 && s[len(s)-1] >= 0x80 && !utf8Start(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= 0xC0 {
		s = s[:len(s)-1] // a lead byte whose continuation was cut
	}
	pre, post := "", ""
	if from > 0 {
		pre = "…"
	}
	if to < len(flat) {
		post = "…"
	}
	return pre + s + post
}

// merge validates the model's answer against the input and the previous
// list and returns the new open list and the newly closed items.
func merge(slug string, a llmAnswer, msgs []decMsg, prev []Decision, now time.Time) (open, closed []Decision) {
	ts := now.UTC().Format(time.RFC3339)
	byRef := map[string]decMsg{}
	for _, m := range msgs {
		byRef[m.Ref] = m
	}
	prevByID := map[string]Decision{}
	for _, p := range prev {
		prevByID[p.ID] = p
	}
	seen := map[string]bool{}
	for _, it := range a.Decisions {
		m, ok := byRef[strings.TrimSpace(it.SourceRef)]
		q := clip(it.Question, 240)
		if !ok || q == "" {
			continue // cites nothing in the input: dropped
		}
		id := ""
		if _, ok := prevByID[it.ID]; ok && it.ID != "" {
			id = it.ID
		}
		if id == "" {
			id = decID(q, m.Key)
			if _, ok := prevByID[id]; !ok {
				// The same question asked again elsewhere, or reworded.
				best, score := "", 0.0
				for _, p := range prev {
					s := similar(p.Question, q)
					if p.Source.Key == m.Key {
						s += 0.25
					}
					if s > score && !seen[p.ID] {
						best, score = p.ID, s
					}
				}
				if score >= 0.75 {
					id = best
				}
			}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		var opts []string
		for _, o := range it.Options {
			if o = clip(o, 80); o != "" && len(opts) < 8 {
				opts = append(opts, o)
			}
		}
		if opts == nil {
			opts = []string{}
		}
		quote := quoteIn(m.Text, it.Quote)
		d := Decision{ID: id, Project: slug, Question: q, Options: opts, Default: clip(it.Default, 80),
			Source:    DecisionSource{Ref: m.Ref, Key: m.Key, TS: m.TS, Role: m.Role, Quote: quote, Excerpt: excerpt(m.Text, quote, 600)},
			FirstSeen: ts, LastSeen: ts}
		if p, ok := prevByID[id]; ok {
			d.FirstSeen = p.FirstSeen
		}
		open = append(open, d)
	}
	reasons := map[string]string{}
	for _, c := range a.Closed {
		if r := clip(c.Reason, 80); r != "" {
			reasons[c.ID] = r
		}
	}
	// With no reason from the model: who spoke last.
	plain := "coordinator dropped it"
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" && !strings.HasPrefix(strings.TrimSpace(msgs[i].Text), "[") {
			plain = "you replied"
			break
		}
		if msgs[i].Role == "coordinator" {
			break
		}
	}
	for _, p := range prev {
		if seen[p.ID] {
			continue
		}
		p.ClosedAt = ts
		p.Reason = reasons[p.ID]
		if p.Reason == "" {
			p.Reason = plain
		}
		closed = append(closed, p)
	}
	if open == nil {
		open = []Decision{}
	}
	return open, closed
}

// ---------------------------------------------------------------- loop

// Run checks the coordinators' conversations and recomputes the ones due.
func (d *Decisions) Run(ctx context.Context) {
	if !d.enabled() {
		return
	}
	tick := min(max(d.dc.Quiet/4, 250*time.Millisecond), 5*time.Second)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.Tick(ctx)
		}
	}
}

func (d *Decisions) Tick(ctx context.Context) {
	now := d.now()
	for _, t := range d.col.decisionTargets() {
		if t.frozen {
			continue
		}
		d.mu.Lock()
		s := d.sched[t.slug]
		if s == nil {
			s = &decSched{}
			d.sched[t.slug] = s
		}
		running, checked := s.running, s.checked
		d.mu.Unlock()
		if running || t.pane == "" {
			continue
		}
		var sig string
		var err error
		if t.path != "" || (t.agentSession == "opencode" && t.session != "") {
			// A transcript is a stat; the database at most every quiet/2.
			if t.path == "" && now.Sub(checked) < max(d.dc.Quiet/2, 5*time.Second) {
				continue
			}
			_, sig, _, err = d.conversation(ctx, t, false)
		} else {
			sig = "screen?" // a pane's history is hashed on the run
		}
		d.mu.Lock()
		s.checked = now
		if err == nil && sig != "" && sig != s.sig && sig != s.pending {
			s.pending, s.changedAt = sig, now
		}
		due := s.pending != "" && now.Sub(s.changedAt) >= d.dc.Quiet && now.Sub(s.lastRun) >= d.dc.Every && !now.Before(d.downUntil)
		if due {
			s.running = true
		}
		d.mu.Unlock()
		if !due {
			continue
		}
		select {
		case d.sem <- struct{}{}:
		default:
			d.mu.Lock()
			s.running = false
			d.mu.Unlock()
			continue
		}
		go func(t decTarget) {
			defer func() { <-d.sem }()
			d.recompute(ctx, t)
		}(t)
	}
}

func (d *Decisions) recompute(ctx context.Context, t decTarget) {
	now := d.now()
	d.mu.Lock()
	s := d.sched[t.slug]
	s.lastRun = now
	d.mu.Unlock()
	finish := func(sig string, ok bool) {
		d.mu.Lock()
		s.running = false
		if ok {
			// What was read is done; a later write shows as a new signature.
			s.sig, s.pending, s.changedAt = sig, "", time.Time{}
		}
		d.mu.Unlock()
	}
	msgs, sig, kind, err := d.conversation(ctx, t, true)
	d.mu.Lock()
	same := sig == s.sig
	d.mu.Unlock()
	if err == nil && kind == "screen" && same {
		finish(sig, true) // the screen did not change
		return
	}
	d.mu.Lock()
	p := d.st.Projects[t.slug]
	if p == nil {
		p = &decProject{Open: []Decision{}, Closed: []Decision{}}
		d.st.Projects[t.slug] = p
	}
	prev := append([]Decision(nil), p.Open...)
	d.mu.Unlock()
	fail := func(err error) {
		d.mu.Lock()
		if p.StaleSince == "" {
			p.StaleSince = now.UTC().Format(time.RFC3339)
		}
		p.Error = err.Error()
		d.save()
		d.mu.Unlock()
		finish(sig, false)
		log.Printf("decisions: %s: %v", t.slug, err)
	}
	if err != nil {
		fail(err)
		return
	}
	ep, err := d.resolve()
	if err != nil {
		d.mu.Lock()
		d.endpoint, d.epReason = "unconfigured", err.Error()
		d.mu.Unlock()
		fail(errors.New("no model endpoint: " + err.Error()))
		return
	}
	win := window(msgs, d.dc.Tokens*4)
	user := decPrompt(t.slug, t.name, now, prev, win)
	cctx, cancel := context.WithTimeout(ctx, d.dc.Timeout)
	a, err := d.call(cctx, ep, user)
	cancel()
	d.mu.Lock()
	d.model = ep.model
	if err != nil {
		if !strings.Contains(err.Error(), "JSON") {
			d.endpoint, d.epReason = "down", err.Error()
			d.downUntil = d.now().Add(min(d.dc.Every, time.Minute))
		}
		d.mu.Unlock()
		fail(err)
		return
	}
	d.endpoint, d.epReason, d.downUntil = "ok", "", time.Time{}
	open, closed := merge(t.slug, a, win, prev, d.now())
	// A closed item that comes back reopens (same id): out of closed.
	ids := map[string]bool{}
	for _, o := range open {
		ids[o.ID] = true
	}
	keep := closed
	cut := d.now().Add(-decClosedKeep)
	for _, c := range p.Closed {
		if ids[c.ID] {
			continue
		}
		if ct, err := time.Parse(time.RFC3339, c.ClosedAt); err == nil && ct.After(cut) {
			keep = append(keep, c)
		}
	}
	if len(keep) > decClosedMax {
		keep = keep[:decClosedMax]
	}
	if keep == nil {
		keep = []Decision{}
	}
	p.Open, p.Closed = open, keep
	p.Updated, p.StaleSince, p.Error, p.Source, p.Sig = d.now().UTC().Format(time.RFC3339), "", "", kind, sig
	d.save()
	d.mu.Unlock()
	finish(sig, true)
	log.Printf("decisions: %s: %d open, %d closed (%d messages, %s)", t.slug, len(open), len(closed), len(win), kind)
}

// ---------------------------------------------------------------- HTTP

type decProjectOut struct {
	Slug   string     `json:"slug"`
	Name   string     `json:"name"`
	Status any        `json:"status"`
	Open   []Decision `json:"open"`
	Closed []Decision `json:"closed"`
}

func (d *Decisions) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/decisions", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, d.report()) })
}

func (d *Decisions) report() map[string]any {
	targets := d.col.decisionTargets()
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	out := []decProjectOut{}
	n := 0
	for _, t := range targets {
		p := d.st.Projects[t.slug]
		if p == nil {
			p = &decProject{Open: []Decision{}, Closed: []Decision{}}
		}
		s := d.sched[t.slug]
		state := "waiting"
		switch {
		case t.frozen:
			state = "frozen"
		case p.StaleSince != "":
			state = "stale"
		case s != nil && s.running:
			state = "running"
		case s != nil && s.pending != "" && !strings.HasPrefix(s.pending, "screen") && p.Updated != "":
			state = "pending"
		case p.Updated != "":
			state = "fresh"
		case t.pane == "":
			state = "no-coordinator"
		}
		st := map[string]any{"state": state, "updated": p.Updated, "stale_since": p.StaleSince, "error": p.Error, "source": p.Source}
		po := decProjectOut{Slug: t.slug, Name: t.name, Status: st, Open: p.Open, Closed: p.Closed}
		if t.frozen {
			po.Open, po.Closed = []Decision{}, []Decision{}
		}
		n += len(po.Open)
		out = append(out, po)
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Open) > len(out[j].Open) })
	ep := d.endpoint
	if !d.enabled() {
		ep = "off"
	}
	reason := d.epReason
	if d.dc.Mode == "on" && !d.enabled() {
		reason = "no model configured: set --decisions-profile (an opencode provider/model profile) or --decisions-url"
	}
	return map[string]any{
		"status":     map[string]any{"enabled": d.enabled(), "endpoint": ep, "reason": reason, "model": d.model, "quiet_s": int(d.dc.Quiet.Seconds()), "every_s": int(d.dc.Every.Seconds())},
		"projects":   out,
		"open_count": n,
		"now":        now.UTC().Format(time.RFC3339),
	}
}
