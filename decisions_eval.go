package main

// decisions-eval: runs the Decisions inbox's prompt, validation and merge
// (decisions.go) against the real model on hand-labelled conversation
// excerpts and reports precision and recall. The excerpts are private
// (real coordinator conversations): keep them out of this repository.
//
//	herdr-dash decisions-eval [flags] case.json…
//
// A case: {"name", "project", "messages": [{"role": "user|coordinator",
// "ts", "text"}], "previous": [{"id", "question", "options", "default"}],
// "expect": {"open": [{"label", "match", "optional"}], "closed": [{"label",
// "match"}]}, "followup": {"messages": […], "expect": {…}}}. "match" is a
// case-insensitive regular expression over a predicted decision's question,
// options and default. A prediction matching any expected item is a true
// positive (optional items neither count for recall nor against precision);
// an expected item matched by any prediction is recalled. A followup
// appends its messages and runs again with the first run's open list as
// the previous one, as the server does.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type evalExpect struct {
	Open []struct {
		Label    string `json:"label"`
		Match    string `json:"match"`
		Optional bool   `json:"optional"`
	} `json:"open"`
	Closed []struct {
		Label string `json:"label"`
		Match string `json:"match"`
	} `json:"closed"`
}

type evalMsg struct {
	Role string `json:"role"`
	TS   string `json:"ts"`
	Text string `json:"text"`
}

type evalCase struct {
	Name     string     `json:"name"`
	Project  string     `json:"project"`
	Messages []evalMsg  `json:"messages"`
	Previous []Decision `json:"previous"`
	Expect   evalExpect `json:"expect"`
	Followup *struct {
		Messages []evalMsg  `json:"messages"`
		Expect   evalExpect `json:"expect"`
	} `json:"followup"`
}

type evalScore struct {
	Case                 string
	Expected             int
	TP, FP, Recalled     int
	ClosedOK, ClosedWant int
	Missed, FalsePos     []string
}

func decisionsEvalMain(args []string) int {
	home, _ := os.UserHomeDir()
	fs := flag.NewFlagSet("decisions-eval", flag.ExitOnError)
	cfg := Config{}
	fs.StringVar(&cfg.SessionProfiles, "session-profiles", filepath.Join(home, ".config/herdr-projects/config.toml"), "herdr-projects profile config")
	fs.StringVar(&cfg.Usage.OpencodeConfig, "opencode-config", filepath.Join(home, ".config/opencode"), "opencode config dir")
	fs.StringVar(&cfg.Decisions.Profile, "profile", os.Getenv("HERDR_DASH_DECISIONS_PROFILE"), "profile whose opencode provider/model is called ($HERDR_DASH_DECISIONS_PROFILE)")
	fs.StringVar(&cfg.Decisions.URL, "url", "", "OpenAI-compatible base URL instead of the profile's")
	fs.StringVar(&cfg.Decisions.Model, "model", "", "model id with --url")
	fs.IntVar(&cfg.Decisions.Tokens, "tokens", 30000, "input budget in tokens (about 4 characters each)")
	out := fs.String("out", "", "write the predictions and scores here (JSON)")
	verbose := fs.Bool("v", false, "print every prediction")
	fs.Parse(args)
	cfg.Decisions.KeyEnv = "HERDR_DASH_DECISIONS_KEY"
	cfg.Decisions.Mode = "on"
	cfg.Decisions.State = "off"
	d := NewDecisions(cfg, nil)
	ep, err := d.resolve()
	if err != nil {
		fmt.Fprintln(os.Stderr, "endpoint:", err)
		return 2
	}
	fmt.Printf("model %s\n\n", ep.model)
	var all []map[string]any
	var tp, fp, rec, exp, cok, cwant int
	for _, path := range fs.Args() {
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		var c evalCase
		if err := json.Unmarshal(b, &c); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
			return 2
		}
		var msgs []decMsg
		add := func(ms []evalMsg) {
			for _, m := range ms {
				role := m.Role
				if role == "assistant" {
					role = "coordinator"
				}
				msgs = append(msgs, decMsg{Key: fmt.Sprintf("c%d", len(msgs)), TS: m.TS, Role: role, Text: m.Text})
			}
		}
		add(c.Messages)
		prev := c.Previous
		runs := []struct {
			name string
			ex   evalExpect
			more []evalMsg
		}{{c.Name, c.Expect, nil}}
		if c.Followup != nil {
			runs = append(runs, struct {
				name string
				ex   evalExpect
				more []evalMsg
			}{c.Name + " (followup)", c.Followup.Expect, c.Followup.Messages})
		}
		for _, r := range runs {
			add(r.more)
			win := window(msgs, d.dc.Tokens*4)
			t0 := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), d.dc.Timeout)
			a, err := d.call(ctx, ep, decPrompt(c.Project, c.Project, time.Now(), prev, win))
			cancel()
			secs := time.Since(t0).Seconds()
			if err != nil {
				fmt.Printf("%-28s ERROR %v\n", r.name, err)
				all = append(all, map[string]any{"case": r.name, "error": err.Error()})
				continue
			}
			open, closed := merge(c.Project, a, win, prev, time.Now())
			s := score(r.name, open, closed, r.ex)
			tp, fp, rec, exp, cok, cwant = tp+s.TP, fp+s.FP, rec+s.Recalled, exp+s.Expected, cok+s.ClosedOK, cwant+s.ClosedWant
			fmt.Printf("%-28s predicted %2d  P %s  R %s  closed %d/%d  %.0fs  (dropped %d invalid)\n", r.name, len(open), ratio(s.TP, s.TP+s.FP), ratio(s.Recalled, s.Expected), s.ClosedOK, s.ClosedWant, secs, len(a.Decisions)-len(open))
			for _, m := range s.Missed {
				fmt.Printf("    missed: %s\n", m)
			}
			for _, m := range s.FalsePos {
				fmt.Printf("    extra:  %s\n", m)
			}
			if *verbose {
				for _, o := range open {
					fmt.Printf("    open:   %s  [%s] default %q  @%s %q\n", o.Question, strings.Join(o.Options, " | "), o.Default, o.Source.Ref, o.Source.Quote)
				}
				for _, o := range closed {
					fmt.Printf("    closed: %s  (%s)\n", o.Question, o.Reason)
				}
			}
			all = append(all, map[string]any{"case": r.name, "open": open, "closed": closed, "tp": s.TP, "fp": s.FP, "recalled": s.Recalled, "expected": s.Expected,
				"closed_ok": s.ClosedOK, "closed_want": s.ClosedWant, "missed": s.Missed, "extra": s.FalsePos, "seconds": secs})
			prev = open
		}
	}
	fmt.Printf("\nall cases: precision %s  recall %s  closed %d/%d\n", ratio(tp, tp+fp), ratio(rec, exp), cok, cwant)
	if *out != "" {
		b, _ := json.MarshalIndent(map[string]any{"model": ep.model, "runs": all, "precision": frac(tp, tp+fp), "recall": frac(rec, exp), "closed_ok": cok, "closed_want": cwant}, "", " ")
		if err := os.WriteFile(*out, b, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	return 0
}

func score(name string, open, closed []Decision, ex evalExpect) evalScore {
	s := evalScore{Case: name}
	text := func(d Decision) string {
		return d.Question + " | " + strings.Join(d.Options, " | ") + " | " + d.Default
	}
	re := func(p string) *regexp.Regexp { return regexp.MustCompile("(?i)" + p) }
	for _, d := range open {
		hit, opt := false, false
		for _, e := range ex.Open {
			if re(e.Match).MatchString(text(d)) {
				if e.Optional {
					opt = true
				} else {
					hit = true
				}
			}
		}
		switch {
		case hit:
			s.TP++
		case !opt:
			s.FP++
			s.FalsePos = append(s.FalsePos, d.Question)
		}
	}
	for _, e := range ex.Open {
		if e.Optional {
			continue
		}
		s.Expected++
		found := false
		for _, d := range open {
			if re(e.Match).MatchString(text(d)) {
				found = true
				break
			}
		}
		if found {
			s.Recalled++
		} else {
			s.Missed = append(s.Missed, e.Label)
		}
	}
	for _, e := range ex.Closed {
		s.ClosedWant++
		for _, d := range closed {
			if re(e.Match).MatchString(text(d)) {
				s.ClosedOK++
				break
			}
		}
	}
	return s
}

func frac(a, b int) float64 {
	if b == 0 {
		return 1
	}
	return float64(a) / float64(b)
}

func ratio(a, b int) string { return fmt.Sprintf("%d/%d=%.2f", a, b, frac(a, b)) }
