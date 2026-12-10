package main

// The write side: a small, allow-listed set of herdr-projects subcommands the
// page may run. Every argument is validated here, free text goes through
// stdin (or one `--text=` argv element for `thread keys`, which has no stdin
// form), and no shell is ever involved. Raw `herdr agent ...` writes are never
// used: herdr-projects owns the refusals (blocked agent, draft in the input
// box, trust screens) and records follow-ups in the task file.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxPromptBytes = 8000
	maxKeysText    = 500
	maxAnswerText  = 2000 // free text typed into a prompt's field
	maxKeys        = 8
	maxBulk        = 200
	maxScreenSubs  = 16
)

// allowedKeys are the key names `thread keys` may press: enough to answer a
// question menu or a permission prompt. No ctrl chords: ctrl+c would kill
// the agent.
var allowedKeys = map[string]bool{
	"enter": true, "esc": true, "up": true, "down": true, "left": true, "right": true,
	"tab": true, "space": true, "backspace": true, "y": true, "n": true,
	"0": true, "1": true, "2": true, "3": true, "4": true, "5": true, "6": true, "7": true, "8": true, "9": true,
}

// codeRe pulls the machine-readable refusal out of a herdr-projects error.
var codeRe = regexp.MustCompile(`\b(agent_blocked|prompt_unconfirmed|draft_in_box|draft_in_field|prompt_gone|prompt_changed|prompt_stuck|pane_changed|agent_not_blocked|agent_alive|confirm_unknown|confirm_used|confirm_expired|confirm_count|plan_changed|not_leftover|not_resolved|pane_gone|agent_working|worktree_group)\b`)

type Actions struct {
	cfg    Config
	col    *Collector
	mu     sync.Mutex // one write command at a time keeps load tiny
	bucket *bucket
	// termBucket limits terminal writes (typing in keys mode sends often;
	// they go to herdr, not herdr-projects).
	termBucket *bucket
	screens    atomic.Int32
}

func NewActions(cfg Config, col *Collector) *Actions {
	return &Actions{cfg: cfg, col: col, bucket: newBucket(cfg.WriteBurst, cfg.WritePerMin), termBucket: newBucket(4*cfg.WriteBurst, 8*cfg.WritePerMin)}
}

// bucket is a token bucket: burst tokens, refilled at perMin a minute.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	burst  float64
	rate   float64 // per second
	last   time.Time
}

func newBucket(burst, perMin int) *bucket {
	return &bucket{tokens: float64(burst), burst: float64(burst), rate: float64(perMin) / 60, last: time.Now()}
}

func (b *bucket) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.tokens = math.Min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type actionResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"`
}

type httpErr struct {
	status int
	msg    string
}

func (e httpErr) Error() string { return e.msg }

// bodyErr is a refusal that answers with a body of its own (status, JSON).
type bodyErr struct {
	status int
	msg    string
	body   any
}

func (e bodyErr) Error() string { return e.msg }

func fail(status int, format string, a ...any) error {
	return httpErr{status, fmt.Sprintf(format, a...)}
}

func (a *Actions) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"read_only": a.cfg.ReadOnly, "auth": a.cfg.Auth, "memex": a.cfg.Memex != "",
			"public_url": a.cfg.PublicURL,
			"voice":      map[string]bool{"intent": a.cfg.Voice.Intent(), "transcribe": a.cfg.Voice.STT(), "local": a.cfg.STT.Local()}})
	})
	// A prompt may carry images (images.go); other thread actions stay small.
	mux.HandleFunc("POST /api/thread/{slug}/{id}/{action}", a.guardN(func(r *http.Request) int64 {
		if r.PathValue("action") == "prompt" {
			return maxMessageBody
		}
		return 64 << 10
	}, a.threadAction))
	mux.HandleFunc("POST /api/thread/{slug}/{id}/term", a.guard(a.threadTerm))
	mux.HandleFunc("POST /api/thread/{slug}/{id}/restart", a.guard(a.threadRestart))
	mux.HandleFunc("POST /api/project/{slug}/term", a.guard(a.coordTerm))
	mux.HandleFunc("POST /api/project/{slug}/restart", a.guard(a.coordRestart))
	mux.HandleFunc("POST /api/project/{slug}/coordinator", a.guardN(func(*http.Request) int64 { return maxMessageBody }, a.coordinator))
	mux.HandleFunc("POST /api/project/{slug}/answer", a.guard(a.coordAnswer))
	mux.HandleFunc("POST /api/project/{slug}/keys", a.guard(a.coordKeys))
	mux.HandleFunc("POST /api/ack", a.guard(a.bulkAck))
	// Anything but POST on a write path is refused, not served as a file.
	for _, p := range []string{"GET /api/thread/{slug}/{id}/{action}", "GET /api/project/{slug}/coordinator", "GET /api/project/{slug}/answer", "GET /api/project/{slug}/keys", "GET /api/project/{slug}/term", "GET /api/project/{slug}/restart", "GET /api/ack"} {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
		})
	}
	mux.HandleFunc("GET /api/thread/{slug}/{id}/screen", a.threadScreen)
	mux.HandleFunc("GET /api/project/{slug}/screen", a.coordScreen)
	mux.HandleFunc("GET /api/thread/{slug}/{id}/history", a.threadHistory)
	mux.HandleFunc("GET /api/project/{slug}/history", a.coordHistory)
	mux.HandleFunc("GET /api/thread/{slug}/{id}/stamps", a.threadStamps)
	mux.HandleFunc("GET /api/project/{slug}/stamps", a.coordStamps)
}

// guard applies the checks every write shares: read-only mode, a JSON body
// (an HTML form cannot send one cross-site without a preflight) and a
// same-origin Origin when the browser sends one.
func (a *Actions) guard(h func(r *http.Request, body []byte) (any, error)) http.HandlerFunc {
	return a.guardN(func(*http.Request) int64 { return 64 << 10 }, h)
}

// guardN is guard with a body of up to limit(r) bytes; a longer one is refused.
func (a *Actions) guardN(limitOf func(*http.Request) int64, h func(r *http.Request, body []byte) (any, error)) http.HandlerFunc {
	return a.guardFull(limitOf, false, h)
}

// guardOpt is guard with a fixed body limit; readOK serves the request in
// --read-only mode too (a POST that only reads, such as a fleet preview).
func (a *Actions) guardOpt(limit int64, readOK bool, h func(r *http.Request, body []byte) (any, error)) http.HandlerFunc {
	return a.guardFull(func(*http.Request) int64 { return limit }, readOK, h)
}

func (a *Actions) guardFull(limitOf func(*http.Request) int64, readOK bool, h func(r *http.Request, body []byte) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		limit := limitOf(r)
		target := strings.TrimPrefix(r.URL.Path, "/api/")
		var err error
		if readOK {
			err = sameOriginJSON(r)
		} else {
			err = a.precheck(r)
		}
		var out any
		if err == nil {
			var body []byte
			body, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
			if err == nil && int64(len(body)) > limit {
				err = fail(http.StatusRequestEntityTooLarge, "the message is too large")
			}
			if err == nil {
				out, err = h(r, body)
			}
		}
		var he httpErr
		var be bodyErr
		switch {
		case errors.As(err, &be):
			log.Printf("action %s from %s: refused %d: %s", target, r.RemoteAddr, be.status, be.msg)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(be.status)
			json.NewEncoder(w).Encode(be.body)
		case err == nil:
			log.Printf("action %s from %s: ok (%s)", target, r.RemoteAddr, time.Since(start).Round(time.Millisecond))
			writeJSON(w, out)
		case errors.As(err, &he):
			log.Printf("action %s from %s: refused %d: %s", target, r.RemoteAddr, he.status, he.msg)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(he.status)
			res := actionResult{Error: he.msg}
			if m := codeRe.FindStringSubmatch(he.msg); m != nil {
				res.Code = m[1]
			}
			json.NewEncoder(w).Encode(res)
		default:
			res := failed(err)
			log.Printf("action %s from %s: failed (%s): %v", target, r.RemoteAddr, time.Since(start).Round(time.Millisecond), err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(res)
		}
	}
}

func (a *Actions) precheck(r *http.Request) error {
	if a.cfg.ReadOnly {
		return fail(http.StatusForbidden, "this dashboard is read-only (--read-only)")
	}
	return sameOriginJSON(r)
}

// sameOriginJSON refuses requests a foreign page could send: a cross-origin
// Origin, a cross-site fetch, or a body that is not JSON.
func sameOriginJSON(r *http.Request) error {
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return fail(http.StatusForbidden, "cross-origin write refused")
		}
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return fail(http.StatusForbidden, "cross-site write refused")
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return fail(http.StatusUnsupportedMediaType, "Content-Type must be application/json")
	}
	return nil
}

// failed turns a herdr-projects error into the page's result.
func failed(err error) actionResult {
	msg := err.Error()
	var ce *cmdError
	if errors.As(err, &ce) {
		msg = ce.Message()
	}
	res := actionResult{Error: msg}
	if m := codeRe.FindStringSubmatch(msg); m != nil {
		res.Code = m[1]
	}
	return res
}

func decode(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return fail(http.StatusBadRequest, "bad JSON body: %v", err)
	}
	return nil
}

// cleanText checks free text: valid UTF-8, within max bytes, not blank, and no
// control characters except newline and tab where multiline is allowed.
func cleanText(s string, max int, multiline bool) (string, error) {
	if !utf8.ValidString(s) {
		return "", fail(http.StatusBadRequest, "text is not UTF-8")
	}
	if len(s) > max {
		return "", fail(http.StatusBadRequest, "text is longer than %d bytes", max)
	}
	for _, r := range s {
		if unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t' || r == '\r')) {
			return "", fail(http.StatusBadRequest, "text holds a control character")
		}
	}
	if strings.TrimSpace(s) == "" {
		return "", fail(http.StatusBadRequest, "text is empty")
	}
	return s, nil
}

// thread validates the path's slug and id and looks the thread up.
func (a *Actions) thread(r *http.Request) (string, string, RawThread, error) {
	slug, id := r.PathValue("slug"), r.PathValue("id")
	if !slugRe.MatchString(slug) || !idRe.MatchString(id) {
		return "", "", RawThread{}, fail(http.StatusBadRequest, "bad thread")
	}
	t, _, ok := a.col.raw(slug, id)
	if !ok {
		return "", "", RawThread{}, fail(http.StatusNotFound, "no thread %s/%s", slug, id)
	}
	return slug, id, t, nil
}

// hp runs one herdr-projects write under the write lock and rate limit.
func (a *Actions) hp(timeout time.Duration, stdin string, args ...string) (string, error) {
	if !a.bucket.take() {
		return "", fail(http.StatusTooManyRequests, "too many writes; wait a moment")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hpLocked(timeout, stdin, args...)
}

func (a *Actions) hpLocked(timeout time.Duration, stdin string, args ...string) (string, error) {
	// Not the request context: a write must not be cut off half way because
	// the browser went away.
	out, err := runIn(context.Background(), timeout, stdin, a.cfg.HerdrProjects, append([]string{"--root", a.cfg.Root}, args...)...)
	return strings.TrimSpace(string(out)), err
}

func (a *Actions) threadAction(r *http.Request, body []byte) (any, error) {
	slug, id, t, err := a.thread(r)
	if err != nil {
		return nil, err
	}
	var out string
	switch r.PathValue("action") {
	case "prompt":
		var req messageReq
		if err := decode(body, &req); err != nil {
			return nil, err
		}
		text, stored, err := req.message(threadImageTarget(slug, t))
		if err != nil {
			return nil, err
		}
		out, err = a.hp(2*time.Minute, text, "thread", "prompt", slug, id, "--text-file", "-")
		a.col.Burst(t.PaneID)
		if err != nil {
			unsent(stored, err)
			return nil, err
		}
		a.col.markSent(slug + "/" + id)
	case "keys":
		var req struct {
			Keys []string
			Text string
		}
		if err := decode(body, &req); err != nil {
			return nil, err
		}
		if len(req.Keys) == 0 || len(req.Keys) > maxKeys {
			return nil, fail(http.StatusBadRequest, "give 1 to %d keys", maxKeys)
		}
		for _, k := range req.Keys {
			if !allowedKeys[k] {
				return nil, fail(http.StatusBadRequest, "key %q is not allowed", k)
			}
		}
		args := append([]string{"thread", "keys", slug, id}, req.Keys...)
		if req.Text != "" {
			text, err := cleanText(req.Text, maxKeysText, false)
			if err != nil {
				return nil, err
			}
			args = append(args, "--text="+text)
		}
		out, err = a.hp(30*time.Second, "", args...)
		a.col.Burst(t.PaneID)
		if err != nil {
			return nil, err
		}
	case "answer":
		var req answerReq
		if err := decode(body, &req); err != nil {
			return nil, err
		}
		if t.PaneID == "" {
			return nil, fail(http.StatusConflict, "%s has no pane", id)
		}
		return a.answer(t.PaneID, req, func(st keyStep) (string, error) {
			args := append([]string{"thread", "keys", slug, id}, st.keys...)
			if st.text != "" {
				args = append(args, "--text="+st.text)
			}
			return a.hpLocked(30*time.Second, "", args...)
		})
	case "next":
		var req struct{ Line int }
		if err := decode(body, &req); err != nil {
			return nil, err
		}
		if req.Line < 1 || req.Line > 99 {
			return nil, fail(http.StatusBadRequest, "line must be 1 to 99")
		}
		out, err = a.hp(2*time.Minute, "", "thread", "next", slug, id, "--line", fmt.Sprint(req.Line))
		a.col.Burst(t.PaneID)
		if err != nil {
			return nil, err
		}
		a.col.markSent(slug + "/" + id)
	case "ack":
		if out, err = a.hp(30*time.Second, "", "thread", "ack", slug, id); err != nil {
			return nil, err
		}
	case "resolve":
		var req struct{ Confirm string }
		if err := decode(body, &req); err != nil {
			return nil, err
		}
		if req.Confirm != slug+"/"+id {
			return nil, fail(http.StatusBadRequest, "resolve needs confirm: %q", slug+"/"+id)
		}
		if out, err = a.hp(3*time.Minute, "", "thread", "resolve", slug, id); err != nil {
			return nil, err
		}
	default:
		return nil, fail(http.StatusNotFound, "unknown action")
	}
	a.col.Kick()
	return actionResult{OK: true, Output: out}, nil
}

func (a *Actions) coordinator(r *http.Request, body []byte) (any, error) {
	slug := r.PathValue("slug")
	if !slugRe.MatchString(slug) {
		return nil, fail(http.StatusBadRequest, "bad project")
	}
	if !a.col.hasProject(slug) {
		return nil, fail(http.StatusNotFound, "no project %s", slug)
	}
	var req messageReq
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	co, live := a.col.coordPane(slug)
	if len(req.Images) > 0 && !live {
		return nil, fail(http.StatusConflict, "images not sent: no coordinator pane of %s is live", slug)
	}
	text, stored, err := req.message(coordImageTarget(a.cfg.Root, slug, co.Agent))
	if err != nil {
		return nil, err
	}
	out, err := a.hp(time.Minute, text, "coordinator", "prompt", slug, "--text-file", "-")
	if live {
		a.col.Burst(co.PaneID)
	}
	if err != nil {
		unsent(stored, err)
		return nil, err
	}
	a.col.Kick()
	return actionResult{OK: true, Output: out}, nil
}

// messageReq is a prompt from a chat box: text, images, or both.
type messageReq struct {
	Text   string    `json:"text"`
	Images []imageIn `json:"images"`
}

// message checks the text, stores the images in it and returns the
// text to send, naming them. With images the text may be empty.
func (m messageReq) message(it imageTarget) (string, []string, error) {
	text := m.Text
	if len(m.Images) == 0 || strings.TrimSpace(text) != "" {
		var err error
		if text, err = cleanText(text, maxPromptBytes, true); err != nil {
			return "", nil, err
		}
	}
	return storeImages(it, text, m.Images)
}

// unsent removes the images of a message refused before anything was typed
// into the pane (rate limit, a blocked agent, a draft in the box). After any
// other failure the text may sit in the pane, so its images stay until the
// sweep (images.go).
func unsent(paths []string, err error) {
	var he httpErr
	if len(paths) > 0 && (errors.As(err, &he) || refusedBeforeTyping.MatchString(err.Error())) {
		removeAll(paths)
	}
}

var refusedBeforeTyping = regexp.MustCompile(`\b(agent_blocked|draft_in_box)\b`)

type bulkResult struct {
	Key   string `json:"key"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// bulkAck acks many threads, one command at a time, for one rate-limit token.
// All keys are validated before anything runs.
func (a *Actions) bulkAck(r *http.Request, body []byte) (any, error) {
	var req struct{ Threads []string }
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if len(req.Threads) == 0 || len(req.Threads) > maxBulk {
		return nil, fail(http.StatusBadRequest, "give 1 to %d threads", maxBulk)
	}
	type key struct{ slug, id string }
	keys := make([]key, 0, len(req.Threads))
	for _, k := range req.Threads {
		slug, id, ok := strings.Cut(k, "/")
		if !ok || !slugRe.MatchString(slug) || !idRe.MatchString(id) {
			return nil, fail(http.StatusBadRequest, "bad thread %q", k)
		}
		keys = append(keys, key{slug, id})
	}
	if !a.bucket.take() {
		return nil, fail(http.StatusTooManyRequests, "too many writes; wait a moment")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	res := make([]bulkResult, 0, len(keys))
	for _, k := range keys {
		br := bulkResult{Key: k.slug + "/" + k.id}
		if _, _, ok := a.col.raw(k.slug, k.id); !ok {
			br.Error = "no such thread"
		} else if _, err := a.hpLocked(30*time.Second, "", "thread", "ack", k.slug, k.id); err != nil {
			br.Error = failed(err).Error
		} else {
			br.OK = true
		}
		log.Printf("action ack %s: ok=%v %s", br.Key, br.OK, br.Error)
		res = append(res, br)
	}
	a.col.Kick()
	return map[string]any{"results": res}, nil
}

type screenEvent struct {
	Screen     string  `json:"screen"`
	ANSI       bool    `json:"ansi,omitempty"`    // Screen keeps its escapes (asked with ?ansi=1)
	Cols       int     `json:"cols,omitempty"`    // the pane's width, with ANSI only
	Pane       string  `json:"pane_id,omitempty"` // the pane read, for writes to name it
	LiveStatus string  `json:"live_status"`
	PaneAlive  bool    `json:"pane_alive"`
	Prompt     *Prompt `json:"prompt,omitempty"`
	// The pane runs no agent now: what runs in its foreground instead.
	AgentExited bool   `json:"agent_exited,omitempty"`
	Shell       bool   `json:"shell,omitempty"`
	Foreground  string `json:"foreground,omitempty"`
}

// screenTarget says which pane a screen stream reads right now: its id,
// whether the pane is alive, and whether it may be read.
type screenTarget func() (pane string, alive, readable bool)

// threadTarget resolves a thread's pane for its screen and history, or
// answers the request with an error.
func (a *Actions) threadTarget(w http.ResponseWriter, r *http.Request) (screenTarget, bool) {
	slug, id := r.PathValue("slug"), r.PathValue("id")
	if !slugRe.MatchString(slug) || !idRe.MatchString(id) {
		http.Error(w, "bad thread", http.StatusBadRequest)
		return nil, false
	}
	if _, _, ok := a.col.raw(slug, id); !ok {
		http.NotFound(w, r)
		return nil, false
	}
	return func() (string, bool, bool) {
		t, alive, ok := a.col.raw(slug, id)
		return t.PaneID, alive, ok && alive && t.Status != "resolved" && t.PaneID != ""
	}, true
}

// coordTarget re-identifies the coordinator's pane on every read, so a
// restarted coordinator is followed and a vanished one is never guessed.
func (a *Actions) coordTarget(w http.ResponseWriter, r *http.Request) (screenTarget, bool) {
	slug := r.PathValue("slug")
	if !slugRe.MatchString(slug) {
		http.Error(w, "bad project", http.StatusBadRequest)
		return nil, false
	}
	if !a.col.hasProject(slug) {
		http.NotFound(w, r)
		return nil, false
	}
	return func() (string, bool, bool) {
		co, ok := a.col.coordPane(slug)
		return co.PaneID, ok, ok
	}, true
}

func (a *Actions) threadScreen(w http.ResponseWriter, r *http.Request) {
	if target, ok := a.threadTarget(w, r); ok {
		a.screenEvents(w, r, target)
	}
}

func (a *Actions) coordScreen(w http.ResponseWriter, r *http.Request) {
	if target, ok := a.coordTarget(w, r); ok {
		a.screenEvents(w, r, target)
	}
}

func (a *Actions) threadHistory(w http.ResponseWriter, r *http.Request) {
	if target, ok := a.threadTarget(w, r); ok {
		a.history(w, r, target)
	}
}

func (a *Actions) coordHistory(w http.ResponseWriter, r *http.Request) {
	if target, ok := a.coordTarget(w, r); ok {
		a.history(w, r, target)
	}
}

var linesRe = regexp.MustCompile(`^[0-9]{1,7}$`)

// history answers a reader scrolling up in a screen box: the pane's last
// ?lines= lines, capped, from a short per-pane cache. Asked for on demand
// only; the page never polls it.
func (a *Actions) history(w http.ResponseWriter, r *http.Request, target screenTarget) {
	q := r.URL.Query().Get("lines")
	if !linesRe.MatchString(q) {
		http.Error(w, "lines: a number of lines", http.StatusBadRequest)
		return
	}
	n, _ := strconv.Atoi(q)
	n = max(liveLines, min(n, maxHistory))
	pane, alive, readable := target()
	ev := map[string]any{"screen": "", "lines": n, "pane_alive": alive}
	if readable {
		s := a.col.History(r.Context(), pane, n, r.URL.Query().Get("ansi") == "1")
		ev["screen"] = s
		// herdr reads back at most herdrReadMax lines, however many are
		// asked for: a short read of exactly that many is its limit, not
		// the start of the pane's history.
		if got := strings.Count(s, "\n") + 1; n > herdrReadMax && got == herdrReadMax {
			ev["limit"] = herdrReadMax
		}
	}
	writeJSON(w, ev)
}

// screenEvents streams a pane's screen over SSE: read every few seconds
// while someone watches, faster for a short burst after a write. With
// ?ansi=1 the screen keeps its escapes (the same read: only the stripping
// is skipped) and the event carries the pane's width.
func (a *Actions) screenEvents(w http.ResponseWriter, r *http.Request, target screenTarget) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", http.StatusInternalServerError)
		return
	}
	if a.screens.Add(1) > maxScreenSubs {
		a.screens.Add(-1)
		http.Error(w, "too many screen streams", http.StatusServiceUnavailable)
		return
	}
	defer a.screens.Add(-1)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	ansi := r.URL.Query().Get("ansi") == "1"
	var last []byte
	var lastRead, lastWrite time.Time
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for first := true; ; first = false {
		if !first {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
			}
		}
		pane, alive, readable := target()
		every := 3 * time.Second
		if a.col.bursting(pane) {
			every = 700 * time.Millisecond
		}
		if !first && time.Since(lastRead) < every {
			if time.Since(lastWrite) > 25*time.Second {
				io.WriteString(w, ": ping\n\n")
				fl.Flush()
				lastWrite = time.Now()
			}
			continue
		}
		lastRead = time.Now()
		ev := screenEvent{PaneAlive: alive}
		if readable {
			ev.Pane = pane
			var raw string
			ev.Screen, raw = a.col.Screen(r.Context(), pane, every-100*time.Millisecond)
			if ansi {
				ev.Screen, ev.ANSI, ev.Cols = raw, true, a.col.paneCols(r.Context(), pane)
			}
			ev.LiveStatus = a.col.liveStatus(pane)
			if ev.LiveStatus == "blocked" {
				ev.Prompt = ParsePrompt(raw, a.col.paneAgent(pane))
			}
			if a.col.paneAgent(pane) == "" {
				ev.AgentExited = true
				if pi, err := a.col.processInfo(r.Context(), pane); err == nil {
					ev.Shell, ev.Foreground = pi.Shell, pi.Foreground
				}
			}
		}
		b, _ := json.Marshal(ev)
		if string(b) == string(last) {
			continue
		}
		last = b
		if _, err := io.WriteString(w, "event: screen\ndata: "+string(b)+"\n\n"); err != nil {
			return
		}
		fl.Flush()
		lastWrite = time.Now()
	}
}

// ---------------------------------------------------------------- prompt answers

type answerReq struct {
	Pane   string `json:"pane"` // the pane the page saw the prompt in, if it knows
	Sig    string `json:"sig"`
	Option int    `json:"option"`
	Text   string `json:"text"`
	Action string `json:"action"` // instead of an option: cancel (Esc), prev, next (question tabs)
}

type keyStep struct {
	keys []string
	text string
}

// answerText checks free text for a prompt's field: typed literally (herdr
// sends it without bracketed paste), so no Tab, Esc or other control
// character that the agent would take as a key. A newline is a line break
// in Claude Code's fields (LF; Enter is CR) and nowhere else.
func answerText(s, harness string) (string, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, " \n")
	if strings.ContainsAny(s, "\t\r") {
		return "", fail(http.StatusBadRequest, "text holds a tab or carriage return, which the agent would take as a key")
	}
	if strings.Contains(s, "\n") && harness != "claude" {
		return "", fail(http.StatusBadRequest, "only Claude Code takes text over several lines; use one line")
	}
	return cleanText(s, maxAnswerText, true)
}

// answerSteps re-reads pane right now, checks it still shows the prompt the
// page answered (same sig), and returns the key presses for the chosen
// option: its keys or, with text, the keys that open its field, the text
// and what follows it. The keys come from the server's own parse, never
// from the page.
func (a *Actions) answerSteps(pane string, req answerReq) ([]keyStep, *Prompt, error) {
	if req.Sig == "" || len(req.Sig) > 64 {
		return nil, nil, fail(http.StatusBadRequest, "sig missing")
	}
	if req.Pane != "" && req.Pane != pane {
		return nil, nil, httpErr{http.StatusConflict, "pane_changed: the agent runs in another pane now; check it and answer again"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	p := a.col.FreshPrompt(ctx, pane, a.col.paneAgent(pane))
	if p == nil {
		return nil, nil, httpErr{http.StatusConflict, "prompt_gone: no prompt shows in the pane now"}
	}
	if p.Sig != req.Sig {
		return nil, nil, httpErr{http.StatusConflict, "prompt_changed: the pane shows another prompt now; check it and answer again"}
	}
	var steps []keyStep
	if req.Action != "" {
		keys := map[string][]string{"cancel": p.Cancel, "prev": p.Prev, "next": p.Next}[req.Action]
		log.Printf("answer pane %s: %s %s", pane, p.Kind, req.Action)
		if len(keys) == 0 {
			return nil, nil, fail(http.StatusConflict, "%s is not possible on this prompt right now", req.Action)
		}
		steps = []keyStep{{keys: keys}}
	} else {
		if req.Option < 0 || req.Option >= len(p.Options) {
			return nil, nil, fail(http.StatusBadRequest, "no option %d", req.Option)
		}
		o := p.Options[req.Option]
		log.Printf("answer pane %s: %s %q", pane, p.Kind, o.Label)
		switch {
		case req.Text == "" && o.Text == "required" && o.Draft == "":
			return nil, nil, fail(http.StatusBadRequest, "%q needs text", o.Label)
		case req.Text == "":
			if len(o.Keys) == 0 {
				return nil, nil, fail(http.StatusConflict, "%q cannot be picked with keys from here (the highlight is not visible); use the keys below the screen", o.Label)
			}
			steps = []keyStep{{keys: o.Keys}}
		case o.Text == "":
			return nil, nil, fail(http.StatusBadRequest, "%q takes no text", o.Label)
		case o.Draft != "":
			return nil, nil, httpErr{http.StatusConflict, "draft_in_field: text is already typed into this field in the pane; send it as it is, or clear it there first"}
		case o.TextKeys == nil:
			return nil, nil, fail(http.StatusConflict, "text for %q cannot be typed from here now (another field in the pane has the keyboard); use the screen", o.Label)
		default:
			text, err := answerText(req.Text, p.Harness)
			if err != nil {
				return nil, nil, err
			}
			if len(o.TextKeys) > 0 {
				steps = append(steps, keyStep{keys: o.TextKeys})
			}
			steps = append(steps, keyStep{keys: o.TextThen, text: text})
		}
	}
	for _, st := range steps {
		for _, k := range st.keys {
			if !allowedKeys[k] {
				return nil, nil, fail(http.StatusBadRequest, "key %q is not allowed", k)
			}
		}
	}
	return steps, p, nil
}

type answerResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
	After  string `json:"after"` // cleared, next (another prompt is up), toggled (multi-select), typed (text left in a field)
	Label  string `json:"label"`
}

// answer checks the request against the pane right now and presses the
// chosen option's keys with send.
func (a *Actions) answer(pane string, req answerReq, send func(keyStep) (string, error)) (any, error) {
	steps, p, err := a.answerSteps(pane, req)
	if err != nil {
		return nil, err
	}
	return a.answerChecked(pane, steps, p, req, send)
}

// answerChecked presses steps once (never again), then watches the pane
// until the prompt is gone, replaced, or (a multi-select toggle) shows the
// new check; a prompt still unchanged after confirmWait is an error.
func (a *Actions) answerChecked(pane string, steps []keyStep, p *Prompt, req answerReq, send func(keyStep) (string, error)) (any, error) {
	if !a.bucket.take() {
		return nil, fail(http.StatusTooManyRequests, "too many writes; wait a moment")
	}
	return a.pressChecked(pane, steps, p, req, send)
}

// pressChecked is answerChecked without the page's rate limit (Night mode
// has a loop limit of its own, night.go).
func (a *Actions) pressChecked(pane string, steps []keyStep, p *Prompt, req answerReq, send func(keyStep) (string, error)) (answerResult, error) {
	label := req.Action
	if label == "" {
		label = p.Options[req.Option].Label
	}
	a.mu.Lock()
	var outs []string
	for i, st := range steps {
		if i > 0 {
			time.Sleep(400 * time.Millisecond) // let the menu open its text field
		}
		out, err := send(st)
		if err != nil {
			a.mu.Unlock()
			a.col.Burst(pane)
			return answerResult{}, err
		}
		outs = append(outs, out)
	}
	a.mu.Unlock()
	a.col.Burst(pane)
	after := a.confirm(pane, p, req, steps[len(steps)-1])
	a.kickSoon()
	log.Printf("answer pane %s: %q -> %s", pane, label, after)
	if after == "" {
		var pressed []string
		for _, st := range steps {
			if st.text != "" {
				pressed = append(pressed, "the text")
			}
			pressed = append(pressed, st.keys...)
		}
		return answerResult{}, httpErr{http.StatusConflict, fmt.Sprintf("prompt_stuck: pressed %s for “%s” but the pane still shows the same prompt after %s; check the screen (nothing was sent again)",
			strings.Join(pressed, " "), label, confirmWait)}
	}
	return answerResult{OK: true, Output: strings.Join(outs, "\n"), After: after, Label: label}, nil
}

// confirmWait bounds how long an answer waits to see the prompt leave.
var confirmWait = 3 * time.Second

// confirm re-reads pane until the prompt p is gone ("cleared"), another
// one is up ("next"), for a multi-select toggle the option's check flipped
// ("toggled"), or text typed with no Enter after it shows in its field
// ("typed"). "" when none of that happened in confirmWait.
func (a *Actions) confirm(pane string, p *Prompt, req answerReq, last keyStep) string {
	agent := a.col.paneAgent(pane)
	// A multi-select row's tick: flipped by its keys, or by text typed into
	// it and Enter (opencode).
	var was *bool
	if req.Action == "" {
		was = p.Options[req.Option].Checked
	}
	typed := last.text != "" && len(last.keys) == 0
	end := time.Now().Add(confirmWait)
	for {
		time.Sleep(250 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		q := a.col.FreshPrompt(ctx, pane, agent)
		cancel()
		opt := req.Option
		switch {
		case q == nil:
			return "cleared"
		case q.Sig != p.Sig:
			return "next"
		case typed && opt < len(q.Options) && sameText(q.Options[opt].Draft, last.text):
			return "typed"
		case was != nil && opt < len(q.Options) && q.Options[opt].Checked != nil && *q.Options[opt].Checked != *was:
			return "toggled"
		}
		if time.Now().After(end) {
			return ""
		}
	}
}

// sameText compares typed text with what a pane shows of it (rewrapped).
func sameText(a, b string) bool {
	return a != "" && strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

// kickSoon refreshes the snapshot now and once more shortly after, when the
// agent has redrawn: the strip learns the prompt cleared.
func (a *Actions) kickSoon() {
	a.col.Kick()
	time.AfterFunc(1500*time.Millisecond, a.col.Kick)
}

// coordVerified finds the project's coordinator pane the strict way the
// panel does, then asks herdr about that pane right now: it must still run
// the same agent session and be blocked on a prompt. Anything else refuses.
func (a *Actions) coordVerified(r *http.Request) (string, Coordinator, error) {
	return a.coordVerifiedSlug(r.PathValue("slug"))
}

func (a *Actions) coordVerifiedSlug(slug string) (string, Coordinator, error) {
	if !slugRe.MatchString(slug) {
		return "", Coordinator{}, fail(http.StatusBadRequest, "bad project")
	}
	if !a.col.hasProject(slug) {
		return "", Coordinator{}, fail(http.StatusNotFound, "no project %s", slug)
	}
	co, ok := a.col.coordPane(slug)
	if !ok {
		return "", Coordinator{}, fail(http.StatusConflict, "no live coordinator pane is identified for %s", slug)
	}
	out, err := run(context.Background(), 5*time.Second, a.cfg.Herdr, "pane", "get", co.PaneID)
	var doc struct {
		Result struct {
			Pane Pane `json:"pane"`
		} `json:"result"`
	}
	if err == nil {
		err = json.Unmarshal(out, &doc)
	}
	if err != nil {
		return "", Coordinator{}, fail(http.StatusConflict, "cannot check the coordinator pane: %v", err)
	}
	got := doc.Result.Pane
	if got.PaneID != co.PaneID || got.Agent != co.Agent || got.session() != a.col.paneSession(co.PaneID) {
		return "", Coordinator{}, fail(http.StatusConflict, "the coordinator pane changed; reload and try again")
	}
	if got.AgentStatus != "blocked" && (got.AgentStatus == "working" || a.col.promptOf(co.PaneID) == nil) {
		return "", Coordinator{}, httpErr{http.StatusConflict, "agent_not_blocked: the coordinator is not waiting on a prompt (it is " + got.AgentStatus + "); send it a message instead"}
	}
	return slug, co, nil
}

// herdrKeys presses keys (after typing text) in a verified coordinator pane
// with herdr itself: herdr-projects has no key command for coordinators.
func (a *Actions) herdrKeys(slug, pane string, st keyStep) (string, error) {
	if st.text != "" {
		if _, err := runIn(context.Background(), 10*time.Second, "", a.cfg.Herdr, "pane", "send-text", pane, st.text); err != nil {
			return "", err
		}
	}
	if len(st.keys) > 0 {
		if _, err := runIn(context.Background(), 10*time.Second, "", a.cfg.Herdr, append([]string{"pane", "send-keys", pane}, st.keys...)...); err != nil {
			return "", err
		}
	}
	log.Printf("coordinator %s keys: pane %s pressed %s (typed %d chars)", slug, pane, strings.Join(st.keys, " "), len([]rune(st.text)))
	return "pressed " + strings.Join(st.keys, " "), nil
}

func (a *Actions) coordAnswer(r *http.Request, body []byte) (any, error) {
	var req answerReq
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	slug, co, err := a.coordVerified(r)
	if err != nil {
		return nil, err
	}
	steps, p, err := a.answerSteps(co.PaneID, req)
	if err != nil {
		return nil, err
	}
	if p.Kind == "trust" {
		return nil, fail(http.StatusForbidden, "trust screens are answered in the coordinator's own pane")
	}
	return a.answerChecked(co.PaneID, steps, p, req, func(st keyStep) (string, error) { return a.herdrKeys(slug, co.PaneID, st) })
}

func (a *Actions) coordKeys(r *http.Request, body []byte) (any, error) {
	var req struct {
		Keys []string
		Text string
	}
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	if len(req.Keys) == 0 || len(req.Keys) > maxKeys {
		return nil, fail(http.StatusBadRequest, "give 1 to %d keys", maxKeys)
	}
	for _, k := range req.Keys {
		if !allowedKeys[k] {
			return nil, fail(http.StatusBadRequest, "key %q is not allowed", k)
		}
	}
	st := keyStep{keys: req.Keys}
	if req.Text != "" {
		text, err := cleanText(req.Text, maxKeysText, false)
		if err != nil {
			return nil, err
		}
		st.text = text
	}
	slug, co, err := a.coordVerified(r)
	if err != nil {
		return nil, err
	}
	if p := a.col.promptOf(co.PaneID); p != nil && p.Kind == "trust" {
		return nil, fail(http.StatusForbidden, "trust screens are answered in the coordinator's own pane")
	}
	if !a.bucket.take() {
		return nil, fail(http.StatusTooManyRequests, "too many writes; wait a moment")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out, err := a.herdrKeys(slug, co.PaneID, st)
	a.col.Burst(co.PaneID)
	if err != nil {
		return nil, err
	}
	a.kickSoon()
	return actionResult{OK: true, Output: out}, nil
}
