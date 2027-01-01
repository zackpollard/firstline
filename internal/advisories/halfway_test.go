package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A day that fails halfway leaves nothing that the next one takes for something else.

func (w *world) brokenDay(what string) {
	w.t.Helper()
	w.broken = regexp.MustCompile(what)
	if _, err := w.day(); err == nil {
		w.t.Errorf("without %s it said nothing", what)
	}
	w.broken = nil
}

func TestTheTextIsAboutTheCommitThatWasTested(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"POST .*/dispatches$", "POST .*/statuses/", "PATCH .*/pulls/1$"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "a", "d")
			w.says(gojaNow, one, gojaNow.version("b"))
			w.mustDay()
			it, before := w.onlyPost(), w.tip()
			contains(t, it.Body, "All tests passed", before)

			w.requires("a", "e") // so the branch needs a new commit
			w.tests = "failure"
			w.brokenDay(what)
			if w.tip() == before {
				t.Fatal("the branch is as it was")
			}
			// Without any word from GitHub about the commit, the merge box would be empty.
			if last := w.statuses[len(w.statuses)-1]; !strings.Contains(what, "statuses") && !strings.HasPrefix(last, w.tip()) {
				t.Errorf("nothing is on the new commit, only %s", last)
			}
			w.mustDay()
			contains(t, it.Body, "Some tests failed", w.tip())
			if len(w.onlyPost().comments) == 0 {
				t.Error("nobody hears of it")
			}
			if !strings.HasSuffix(w.statuses[len(w.statuses)-1], " failure") || !slices.Contains(w.runs, w.tip()) {
				t.Errorf("tested %v and said %v", w.runs, w.statuses)
			}
			if p := w.mustDay(); p.tells() {
				t.Errorf("then it planned %+v", p)
			}
		})
	}
}

func TestNewsThatDidntGetThroughIsSaidTheNextDay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.says(wazeroNow, two, "1.12.8")
	w.mustDay()
	w.says(gojaNow, three, gojaNow.version("c"))
	w.brokenDay("POST .*/issues/1/comments$")
	w.mustDay()
	if it := w.posts[0]; len(it.comments) != 1 || !strings.Contains(it.comments[0], three) {
		t.Errorf("commented %q", it.comments)
	}

	const four = "GHSA-dddd-dddd-dddd"
	w.says(wazeroNow, four, "1.12.9")
	w.brokenDay("POST .*/issues/2/comments$")
	w.mustDay()
	w.mustDay()
	if it := w.posts[1]; len(it.comments) != 1 || !strings.Contains(it.comments[0], four) {
		t.Errorf("commented %q", it.comments)
	}
}

func TestWhatIsOverIsClosedOrStaysKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	it := w.onlyPost()
	w.advisories[gojaNow.engine.repo][0]["withdrawn_at"] = "2026-01-01T00:00:00Z"
	w.brokenDay("PATCH ")
	if it.State != "open" || !mark.MatchString(it.Body) {
		t.Errorf("it's %s, with\n%s", it.State, it.Body)
	}
	w.mustDay()
	if it.State != "closed" || !strings.HasPrefix(it.Body, "**This is over.**") {
		t.Errorf("it's %s, with\n%s", it.State, it.Body)
	}
	w.advisories = map[string][]map[string]any{}
	w.says(gojaNow, one, gojaNow.version("b"))
	if w.mustDay(); len(w.posts) != 2 {
		t.Error("closing it looks like somebody's no")
	}

	// GitHub allows one open pull request for the branch, also if its text isn't ours any more.
	it = w.posts[1]
	it.Body, it.User["login"] = "Mine now", "someone"
	w.says(gojaNow, two, gojaNow.version("c"))
	w.mustDay()
	if len(w.posts) != 2 {
		t.Errorf("%d were opened", len(w.posts))
	}
	contains(t, it.Body, one, two, "All tests passed")
}

// Go doesn't try a download twice, and there's no telling its "no" from trouble by what it prints.
func TestADownloadThatFailsIsNoAnswer(t *testing.T) {
	t.Parallel()
	b := regexp.QuoteMeta(gojaNow.version("b"))
	for _, what := range []string{"goja/@v/" + b + ".zip$", "goja/@v/.*info$", "wazero/@v/v1.12.0.zip$", "."} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "a", "d")
			w.says(gojaNow, one, gojaNow.version("b"))
			if what == "." { // then nothing is opened either
				w.noModule = regexp.MustCompile(what)
				if _, err := w.day(); err == nil || len(w.writes) != 0 {
					t.Errorf("it said %v and wrote %v", err, w.writes)
				}
				w.noModule = nil
			}
			w.mustDay()
			writes := len(w.writes)
			w.noModule = regexp.MustCompile(what)
			if _, err := w.day(); err == nil || len(w.writes) != writes {
				t.Errorf("it said %v and wrote %v", err, w.writes[writes:])
			}
			if strings.Contains(regexp.MustCompile(`(?s)::stop-commands::(\w+)\n.*?\n::\w+::`).ReplaceAllString(w.log.String(), ""), "@everybody") {
				t.Error("an answer got into the log")
			}
			w.noModule = nil
			if p := w.mustDay(); p.tells() || w.onlyPost().State != "open" {
				t.Errorf("planned %+v", p)
			}
		})
	}
}

func TestADownloadThatWorksTheSecondTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.failures = 2
	w.mustDay()
	if w.onlyPost().Pull == nil || w.failures != 0 {
		t.Errorf("opened %+v with %d failures left", w.onlyPost(), w.failures)
	}
}
