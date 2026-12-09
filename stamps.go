package main

// Message times for the timestamp gutter of View mode (static/scrollback.js):
// when each user and assistant message of a pane's agent session was
// written, from the agent's own transcript, so Codex and opencode windows
// show times as Claude's do. Read-only and local: the transcript is read
// where it lies and only a message's role, time and first line (what the
// screen already shows, to line it up with its row) go to the page.
//
// Reads are incremental and on demand: only while a window with the gutter
// on is streaming does the page ask, and each ask reads what was appended
// to the transcript since the last (JSONL), or the last minute of the
// opencode session (SQLite, at most every two seconds). No herdr calls.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

type stampMsg struct {
	T    int64  `json:"t"` // epoch ms
	Role string `json:"role"`
	Text string `json:"text"` // the first line with any letter or digit, cut short
}

// stampLog is one transcript's messages as read so far.
type stampLog struct {
	mu      sync.Mutex
	gen     uint64 // changes when the log is read afresh
	file    os.FileInfo
	offset  int64 // JSONL: bytes parsed, through the last complete line
	base    int   // messages dropped from the front (stampKeep)
	msgs    []stampMsg
	ids     map[string]int // opencode: part id -> index in msgs
	checked time.Time      // opencode: the last query
	reason  string         // opencode: why the last query failed
	used    time.Time
}

const (
	stampKeep    = 3000            // messages kept per transcript
	stampFirst   = 8 * 1024 * 1024 // a first read starts this far from a large file's end
	stampLine    = 160             // runes of a message's first line
	opencodeGap  = 2 * time.Second // between opencode queries of one session
	stampIdleTTL = 10 * time.Minute
)

var stampGen atomic.Uint64

type stampStore struct {
	mu   sync.Mutex
	logs map[string]*stampLog
}

// log returns the log for key, made afresh when fresh is true or new.
func (s *stampStore) log(key string) *stampLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logs == nil {
		s.logs = map[string]*stampLog{}
	}
	now := time.Now()
	for k, l := range s.logs {
		if k != key && now.Sub(l.used) > stampIdleTTL {
			delete(s.logs, k)
		}
	}
	l := s.logs[key]
	if l == nil {
		l = &stampLog{gen: stampGen.Add(1)}
		s.logs[key] = l
	}
	l.used = now
	return l
}

// reset forgets what was read; called with l.mu held (kept as it is).
func (l *stampLog) reset() {
	l.gen = stampGen.Add(1)
	l.file, l.offset, l.base, l.msgs, l.ids, l.checked, l.reason = nil, 0, 0, nil, nil, time.Time{}, ""
}

func (l *stampLog) add(m stampMsg) {
	l.msgs = append(l.msgs, m)
	if cut := len(l.msgs) - stampKeep; cut > 0 {
		l.msgs = append([]stampMsg(nil), l.msgs[cut:]...)
		l.base += cut
		for id, i := range l.ids {
			if i < cut {
				delete(l.ids, id)
			} else {
				l.ids[id] = i - cut
			}
		}
	}
}

// StampsReply answers the page: the messages from index From on (absolute),
// of Total. Gen names the read: a different one means start over.
type StampsReply struct {
	Source   string     `json:"source"` // codex, claude, opencode; "" when none is readable
	Reason   string     `json:"reason,omitempty"`
	Gen      uint64     `json:"gen"`
	From     int        `json:"from"`
	Total    int        `json:"total"`
	Read     int64      `json:"read"` // transcript bytes this ask read
	Messages []stampMsg `json:"messages"`
}

// Stamps reads the message times of pane's agent session, from message
// index after on when gen is the log's current one.
func (c *Collector) Stamps(ctx context.Context, pane string, gen uint64, after int) StampsReply {
	out := StampsReply{Messages: []stampMsg{}}
	c.mu.Lock()
	p, ok := c.panes[pane]
	agent, id, path := "", "", ""
	if ok && p.AgentSession != nil && p.AgentSession.Agent == p.Agent {
		agent, id = p.Agent, p.session()
	}
	if id != "" && !strings.ContainsAny(id, "/\\*?[") && (agent == "codex" || agent == "claude") {
		c.lastTranscript(p)
		path = c.transcript[id].path
	}
	c.mu.Unlock()
	if id == "" || strings.ContainsAny(id, "/\\*?[") {
		out.Reason = "The pane reports no agent session"
		return out
	}
	var l *stampLog
	switch agent {
	case "codex", "claude":
		if path == "" {
			out.Reason = "No transcript found for this session"
			return out
		}
		l = c.stampLogs.log(path)
		l.mu.Lock()
		defer l.mu.Unlock()
		n, err := l.readJSONL(path, agent)
		if err != nil {
			out.Reason = "Transcript unreadable"
			return out
		}
		out.Read = n
	case "opencode":
		if c.cfg.OpencodeDB == "" {
			out.Reason = "No opencode database configured"
			return out
		}
		l = c.stampLogs.log("opencode:" + id)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.readOpencode(ctx, c.cfg.OpencodeDB, id)
		if l.reason != "" {
			out.Reason = l.reason
			if len(l.msgs) == 0 && l.base == 0 {
				out.Gen = l.gen
				return out
			}
		}
	default:
		out.Reason = "This agent keeps no transcript Dash can read"
		return out
	}
	out.Source, out.Gen = agent, l.gen
	out.Total = l.base + len(l.msgs)
	from := after
	if gen != l.gen || from < l.base || from > out.Total {
		from = l.base
	}
	out.From = from
	out.Messages = append(out.Messages, l.msgs[from-l.base:]...)
	return out
}

// readJSONL parses the complete lines appended since the last read and
// returns the bytes read. A file replaced, shrunk or far behind is read
// afresh (its end only when large).
func (l *stampLog) readJSONL(path, agent string) (int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if l.file != nil && (!os.SameFile(l.file, st) || st.Size() < l.offset || st.Size()-l.offset > stampFirst) {
		l.reset()
	}
	l.file = st
	if st.Size() == l.offset {
		return 0, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	from, cut := l.offset, false
	if from == 0 && st.Size() > stampFirst {
		from, cut = st.Size()-stampFirst, true
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return 0, err
	}
	b, err := io.ReadAll(io.LimitReader(f, st.Size()-from))
	if err != nil {
		return 0, err
	}
	n := int64(len(b))
	if cut {
		i := bytes.IndexByte(b, '\n') + 1 // the first line is cut
		b, from = b[i:], from+int64(i)
	}
	b = b[:bytes.LastIndexByte(b, '\n')+1]
	l.offset = from + int64(len(b))
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		for _, m := range parseStampLine(sc.Bytes(), agent) {
			l.add(m)
		}
	}
	return n, nil
}

type stampRecord struct {
	Timestamp   string `json:"timestamp"`
	Type        string `json:"type"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	Payload     struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"payload"`
	Message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// parseStampLine: a Codex response_item message, or a Claude user or
// assistant record's text blocks (one message each, as Claude draws them).
// Injected context (text starting with "<") and tool traffic are skipped.
func parseStampLine(line []byte, agent string) []stampMsg {
	if !bytes.Contains(line, []byte(`"timestamp"`)) {
		return nil
	}
	var r stampRecord
	if json.Unmarshal(line, &r) != nil {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, r.Timestamp)
	if err != nil {
		return nil
	}
	var out []stampMsg
	push := func(role, text string) {
		if strings.HasPrefix(strings.TrimSpace(text), "<") {
			return
		}
		if s := firstLine(text); s != "" {
			out = append(out, stampMsg{T: t.UnixMilli(), Role: role, Text: s})
		}
	}
	switch agent {
	case "codex":
		if r.Type != "response_item" || r.Payload.Type != "message" || (r.Payload.Role != "user" && r.Payload.Role != "assistant") {
			return nil
		}
		var text strings.Builder
		for _, c := range r.Payload.Content {
			if c.Type == "input_text" || c.Type == "output_text" {
				text.WriteString(c.Text)
			}
		}
		push(r.Payload.Role, text.String())
	case "claude":
		if (r.Type != "user" && r.Type != "assistant") || r.IsMeta || r.IsSidechain {
			return nil
		}
		var s string
		if json.Unmarshal(r.Message.Content, &s) == nil {
			push(r.Type, s)
			return out
		}
		var blocks []struct{ Type, Text string }
		json.Unmarshal(r.Message.Content, &blocks)
		for _, b := range blocks {
			if b.Type == "text" {
				push(r.Type, b.Text)
			}
		}
	}
	return out
}

// firstLine is text's first line with a letter or digit, trimmed and cut.
func firstLine(text string) string {
	for _, ln := range strings.Split(text, "\n") {
		if strings.IndexFunc(ln, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 {
			continue
		}
		ln = strings.TrimSpace(ln)
		if r := []rune(ln); len(r) > stampLine {
			ln = string(r[:stampLine])
		}
		return ln
	}
	return ""
}

// readOpencode asks the opencode database for the session's text parts of
// the last minute before the newest one known (parts are written as they
// stream), at most every opencodeGap. Read-only through the sqlite3 CLI
// with a short busy wait: a locked or missing database is a reason, never
// a wait, and keeps what was read before.
func (l *stampLog) readOpencode(ctx context.Context, db, id string) {
	if time.Since(l.checked) < opencodeGap {
		return
	}
	l.checked = time.Now()
	if _, err := os.Stat(db); err != nil {
		l.reset()
		l.checked = time.Now()
		l.reason = "opencode database not found"
		return
	}
	var since int64
	if n := len(l.msgs); n > 0 {
		since = l.msgs[n-1].T - 60_000
	}
	if l.ids == nil {
		l.ids = map[string]int{}
	}
	query := `SELECT json_object('id',p.id,'role',json_extract(m.data,'$.role'),` +
		`'t',COALESCE(json_extract(p.data,'$.time.start'),json_extract(m.data,'$.time.created'),p.time_created),` +
		`'text',substr(json_extract(p.data,'$.text'),1,2000)) ` +
		`FROM part p JOIN message m ON m.id=p.message_id ` +
		`WHERE p.session_id='` + strings.ReplaceAll(id, "'", "''") + `' AND json_extract(p.data,'$.type')='text' ` +
		`AND COALESCE(json_extract(p.data,'$.synthetic'),0)=0 AND json_extract(m.data,'$.role') IN ('user','assistant') ` +
		`AND p.time_created>=` + strconv.FormatInt(since, 10) + ` ORDER BY p.time_created, p.id LIMIT 2000;`
	out, err := run(ctx, 1500*time.Millisecond, "sqlite3", "-readonly", "-cmd", ".timeout 300", db, query)
	if err != nil {
		l.reason = "opencode database unreadable"
		var ce *cmdError
		if errors.As(err, &ce) && (strings.Contains(ce.stderr, "locked") || strings.Contains(ce.stderr, "busy")) || errors.Is(err, context.DeadlineExceeded) {
			l.reason = "opencode database is busy (locked by a writer)"
		}
		return
	}
	l.reason = ""
	var fresh []stampMsg
	for _, line := range strings.Split(string(out), "\n") {
		var m struct {
			ID, Role, Text string
			T              json.Number
		}
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		t, _ := m.T.Float64()
		s := firstLine(m.Text)
		if s == "" || strings.HasPrefix(strings.TrimSpace(m.Text), "<") {
			continue
		}
		msg := stampMsg{T: int64(t), Role: m.Role, Text: s}
		if i, ok := l.ids[m.ID]; ok {
			l.msgs[i] = msg // a part still streaming
			continue
		}
		fresh = append(fresh, msg)
		l.ids[m.ID] = len(l.msgs) + len(fresh) - 1
	}
	for _, m := range fresh {
		l.add(m)
	}
}

// stamps answers GET …/stamps?gen=&after= for a window's pane.
func (a *Actions) stamps(w http.ResponseWriter, r *http.Request, target screenTarget) {
	gen, _ := strconv.ParseUint(r.URL.Query().Get("gen"), 10, 64)
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	pane, _, readable := target()
	if !readable {
		writeJSON(w, StampsReply{Messages: []stampMsg{}, Reason: "No live pane"})
		return
	}
	writeJSON(w, a.col.Stamps(r.Context(), pane, gen, after))
}

func (a *Actions) threadStamps(w http.ResponseWriter, r *http.Request) {
	if target, ok := a.threadTarget(w, r); ok {
		a.stamps(w, r, target)
	}
}

func (a *Actions) coordStamps(w http.ResponseWriter, r *http.Request) {
	if target, ok := a.coordTarget(w, r); ok {
		a.stamps(w, r, target)
	}
}
