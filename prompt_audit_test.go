package main

// Prompt audits against live panes: Dash's own read, parse and answer path
// (FreshPrompt, answerSteps, the key presses, the confirmation re-read)
// pointed at a real herdr pane. Skipped unless the environment names one, so
// `go test` never touches a pane:
//
//	AUDIT_PANE=w1:p2 go test -run TestAuditPrompt -v .        # read and parse only
//	AUDIT_PANE=w1:p2 AUDIT_OPTION=1 go test -run TestAuditPrompt -v .
//	AUDIT_PANE=w1:p2 AUDIT_OPTION=3 AUDIT_TEXT='use sqlite' go test ...
//	AUDIT_PANE=w1:p2 AUDIT_ACTION=cancel go test ...
//	AUDIT_SAVE=dir/name.ansi also saves the screen the parse saw.
//
// Answer only in a scratch pane of your own: it presses keys.

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestAuditPrompt(t *testing.T) {
	pane := os.Getenv("AUDIT_PANE")
	if pane == "" {
		t.Skip("AUDIT_PANE not set")
	}
	cfg := Config{Herdr: envOr("AUDIT_HERDR", "herdr"), Poll: time.Second, WriteBurst: 10, WritePerMin: 60}
	col := NewCollector(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	col.refreshPanes(ctx)
	agent := col.paneAgent(pane)
	raw := col.readPaneANSI(ctx, pane, liveLines)
	if f := os.Getenv("AUDIT_SAVE"); f != "" {
		if err := os.WriteFile(f, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := col.FreshPrompt(ctx, pane, agent)
	b, _ := json.MarshalIndent(p, "", "  ")
	t.Logf("pane %s agent %q status %q\n%s", pane, agent, col.liveStatus(pane), b)
	opt, action := os.Getenv("AUDIT_OPTION"), os.Getenv("AUDIT_ACTION")
	if p == nil || (opt == "" && action == "") {
		return
	}
	req := answerReq{Sig: p.Sig, Action: action, Text: os.Getenv("AUDIT_TEXT")}
	if opt != "" {
		n, err := strconv.Atoi(opt)
		if err != nil {
			t.Fatal(err)
		}
		req.Option = n
	}
	a := NewActions(cfg, col)
	res, err := a.answer(pane, req, func(st keyStep) (string, error) { return a.herdrKeys("audit", pane, st) })
	t.Logf("answer: %+v err: %v", res, err)
	if err != nil {
		t.Fail()
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
