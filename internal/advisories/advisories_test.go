package main

import (
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func (w *world) onlyPost() *fakePost {
	w.t.Helper()
	if len(w.posts) != 1 {
		w.t.Fatalf("%d were opened, want one\n%s", len(w.posts), w.log.String())
	}
	return w.posts[0]
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("this isn't in there: %q\n%s", part, text)
		}
	}
}

func TestNothingToDo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "c", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.says(wazeroNow, two, "1.11.2", "1.12.0")
	w.says(gojaNow, three, "")
	w.advisories[gojaNow.engine.repo][1]["withdrawn_at"] = "2026-01-01T00:00:00Z"
	p := w.mustDay()
	if p.tells() || p.Try || len(w.writes) != 0 {
		t.Errorf("planned %+v and wrote %v", p, w.writes)
	}
}

func TestAnUpdateIsTestedAndProposedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.says(gojaNow, two, gojaNow.version("c"))
	w.mustDay()

	// c has both fixes. There's something newer, and nobody asked for it.
	if goja, wazero := w.proposes(); goja != gojaNow.version("c") || wazero != "v1.12.0" {
		t.Errorf("proposed %s and %s", goja, wazero)
	}
	tip := git(t, w.origin, "rev-parse", branch)
	if want := []string{tip + " pending", tip + " success"}; !slices.Equal(w.statuses, want) || !slices.Equal(w.runs, []string{tip}) {
		t.Errorf("tested %v and said %v, want %v", w.runs, w.statuses, want)
	}
	if files := git(t, w.origin, "diff", "--name-only", "main", branch); files != "README.md\ndeploy/helm/firstline/Chart.yaml\ngo.mod\ngo.sum" {
		t.Errorf("it changes %s", files)
	}
	contains(t, git(t, w.origin, "show", branch+":README.md"), "firstline:0.15.1\n")
	if log := git(t, w.origin, "log", "--reverse", "--format=%B", "main.."+branch); log != "fix(plugins): update goja for 2 advisories\n\n"+one+"\n"+two+"\n\nchore: release 0.15.1" {
		t.Errorf("the commits say %q", log)
	}

	it := w.onlyPost()
	if it.Pull == nil || !it.assigned || it.Title != "fix(plugins): update goja for 2 advisories" {
		t.Errorf("opened %+v", it)
	}
	contains(t, it.Body, one, two, "critical", "`A hole in aaaa`", "All tests passed", "brings code in JavaScript",
		"`"+gojaNow.version("a")+"` to `"+gojaNow.version("c")+"`", "`0.15.0` to `0.15.1`", tip, "/actions/runs/1",
		"https://github.example/someone/firstline/releases/new?", "tag=v0.15.1", "target=main", "compare/v0.15.0...main")
	if strings.Contains(it.Body, "WebAssembly") || strings.Contains(it.Body, "wazero") {
		t.Errorf("the other engine is in it:\n%s", it.Body)
	}

	// The next day has no news.
	writes := len(w.writes)
	if p := w.mustDay(); p.tells() || len(w.writes) != writes {
		t.Errorf("planned %+v and wrote %v", p, w.writes[writes:])
	}

	// Once it's merged, only the release is left to do. Its number is on main already.
	w.merge(it)
	w.mustDay()
	if len(w.posts) != 2 || w.posts[1].Pull != nil {
		t.Fatalf("nobody hears that it isn't released: %d posts", len(w.posts))
	}
	contains(t, w.posts[1].Body, "Firstline 0.15.0 has a security hole", "tag=v0.15.1")
	if strings.Contains(w.posts[1].Body, "version.sh") {
		t.Error("main has the number already")
	}
	w.releases("v0.15.1")
	w.mustDay()
	writes = len(w.writes)
	if p := w.mustDay(); p.tells() || len(w.writes) != writes || w.posts[1].State != "closed" {
		t.Errorf("planned %+v and wrote %v", p, w.writes[writes:])
	}
}

func TestBothEnginesGoIntoOnePullRequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "b")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.says(wazeroNow, two, "v1.11.2, v1.12.1")
	w.mustDay()
	if goja, wazero := w.proposes(); goja != gojaNow.version("b") || wazero != "v1.11.2" {
		t.Errorf("proposed %s and %s", goja, wazero)
	}
	contains(t, w.onlyPost().Body, "JavaScript and WebAssembly")
	contains(t, w.onlyPost().Title, "goja and wazero")
}

func TestAClosedPullRequestIsANo(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	w.onlyPost().State = "closed"
	writes := len(w.writes)
	if w.mustDay(); len(w.writes) != writes {
		t.Errorf("asked again: %v", w.writes[writes:])
	}

	// Another advisory is another question. Its update happens to have the other fix too.
	w.says(gojaNow, two, gojaNow.version("c"))
	w.mustDay()
	if len(w.posts) != 2 {
		t.Fatalf("%d were opened", len(w.posts))
	}
	contains(t, w.posts[1].Body, one, two)
	if p := w.mustDay(); p.tells() {
		t.Errorf("the next day it planned %+v", p)
	}
}

// What somebody has said no to, or merged, doesn't make the next update bigger than it has to be.
func TestANoStaysOutOfTheNextUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	w.onlyPost().State = "closed"
	w.says(wazeroNow, two, "1.12.1")
	w.mustDay()
	if goja, wazero := w.proposes(); goja != gojaNow.version("a") || wazero != "v1.12.1" {
		t.Errorf("proposed %s and %s", goja, wazero)
	}
	if strings.Contains(w.posts[1].Body+w.posts[1].Title, "goja") {
		t.Errorf("goja is in it:\n%s", w.posts[1].Body)
	}

	for _, merged := range []bool{false, true} {
		w := newWorld(t, "a", "d")
		w.newest(gojaNow, "b")
		w.says(gojaNow, one, "")
		w.mustDay()
		if w.onlyPost().State = "closed"; merged {
			w.merge(w.onlyPost())
			w.release = ""
		}
		w.newest(gojaNow, "e")
		w.says(gojaNow, two, gojaNow.version("c"))
		w.mustDay()
		if goja, _ := w.proposes(); goja != gojaNow.version("c") {
			t.Errorf("merged %v: it proposes %s, and two is fixed in c", merged, goja)
		}
		if body := w.posts[1].Body; strings.Contains(body, one) || strings.Contains(body, "whether that has the fix") {
			t.Errorf("merged %v: the old question is in it:\n%s", merged, body)
		}
	}
}

func TestAnOpenPullRequestIsChangedAndNotDoubled(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	w.says(gojaNow, two, gojaNow.version("c"))
	w.mustDay()
	it := w.onlyPost()
	contains(t, it.Body, one, two)
	if goja, _ := w.proposes(); goja != gojaNow.version("c") {
		t.Errorf("proposed %s", goja)
	}
	if len(it.comments) != 1 || !strings.Contains(it.comments[0], two) || strings.Contains(it.comments[0], one) {
		t.Errorf("commented %q", it.comments)
	}

	// Main can go on without it, as long as merging still does the same.
	write(t, w.main+"/other.txt", "Something else")
	w.commits("Something else")
	runs := len(w.runs)
	if w.mustDay(); len(w.runs) != runs {
		t.Error("tested again for nothing")
	}
	// Another version of the other engine doesn't fit with the branch. That's no news for a person.
	w.requires("a", "e")
	w.mustDay()
	if _, wazero := w.proposes(); wazero != "v1.12.1" || len(w.runs) != runs+1 || len(w.onlyPost().comments) != 1 {
		t.Errorf("proposed wazero %s after %d runs, with %q", wazero, len(w.runs), w.onlyPost().comments)
	}

	// When main has the fixes, it's over, and closing it isn't a person's no.
	w.requires("c", "e")
	w.release = ""
	if w.mustDay(); it.State != "closed" {
		t.Error("it's still open")
	}
	w.requires("a", "e")
	w.mustDay()
	if len(w.posts) != 2 {
		t.Errorf("%d were opened after main went back", len(w.posts))
	}
}

func TestSomebodyElsesCommitsStay(t *testing.T) {
	t.Parallel()
	for name, change := range map[string][]string{
		"a commit":        {"commit", "--quiet", "--message", "Repair a test"},
		"an amended one":  {"commit", "--quiet", "--amend", "--no-edit"},
		"a merge of main": {"merge", "--quiet", "--no-ff", "--message", "Merge", "origin/main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "a", "d")
			w.tests = "failure"
			w.says(gojaNow, one, gojaNow.version("b"))
			w.mustDay()
			write(t, w.main+"/other.txt", "Something else")
			w.commits("Something else")
			w.onBranch(func() {
				if change[0] == "commit" {
					write(t, w.main+"/main_test.go", "package main\n")
					git(t, w.main, "add", "--all")
				}
				w.person(change...)
			})
			theirs := w.tip()

			writes := len(w.writes)
			for _, byClock := range []bool{true, false} {
				if _, err := w.dayFrom(byClock); err != nil || len(w.writes) != writes {
					t.Errorf("%v, and wrote %v", err, w.writes[writes:])
				}
			}
			w.says(gojaNow, two, gojaNow.version("c"))
			w.mustDay()
			w.mustDay()
			it := w.onlyPost()
			if len(it.comments) != 1 {
				t.Fatalf("commented %q", it.comments)
			}
			contains(t, it.comments[0], one, two, "go get github.com/dop251/goja@"+gojaNow.version("c"), "releases/new?body=")
			w.advisories[gojaNow.engine.repo][1]["withdrawn_at"] = "2026-01-01T00:00:00Z"
			w.mustDay()
			if len(it.comments) != 2 || strings.Contains(it.comments[1], two) {
				t.Errorf("after one was withdrawn it says %q", it.comments[1:])
			}
			if w.tip() != theirs {
				t.Error("their commit is gone")
			}

			// Once the pull request is closed, the next one needs the branch. Their work moves to another.
			it.State = "closed"
			w.says(wazeroNow, three, "1.12.1")
			w.mustDay()
			kept := branch + "-" + theirs[:7]
			if git(t, w.origin, "rev-parse", kept) != theirs {
				t.Error("their commit is gone")
			}
			if len(w.posts) != 2 {
				t.Fatalf("%d were opened", len(w.posts))
			}
			contains(t, w.posts[1].Body, "/tree/"+kept)
		})
	}
}

func TestAnAdvisoryThatNamesNoVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.newest(gojaNow, "d")
	w.says(gojaNow, one, "")
	w.mustDay()
	if goja, _ := w.proposes(); goja != gojaNow.version("d") {
		t.Errorf("proposed %s", goja)
	}
	it := w.onlyPost()
	contains(t, it.Body, "doesn't say whether that has the fix", "If the fix isn't in there, don't merge this")

	// Somebody reads that one, so a newer one doesn't matter.
	w.newest(gojaNow, "e")
	writes := len(w.writes)
	if w.mustDay(); len(w.writes) != writes {
		t.Errorf("wrote %v", w.writes[writes:])
	}

	// They've merged it, so they think that it has the fix. Then people have to get it.
	w.merge(it)
	w.mustDay()
	if len(w.posts) != 2 || w.posts[1].Pull != nil {
		t.Fatalf("nobody hears that it isn't released: %d posts", len(w.posts))
	}
	contains(t, w.posts[1].Body, "Firstline 0.15.0 has a security hole", "tag=v0.15.1", one)
	w.releases("v0.15.1")
	if w.mustDay(); w.posts[1].State != "closed" {
		t.Error("it's released and still open")
	}
	// After that nobody asks again, whether or not there's a newer one.
	writes = len(w.writes)
	for range 2 {
		if w.mustDay(); len(w.writes) != writes {
			t.Errorf("wrote %v", w.writes[writes:])
		}
		if goja := w.projects[gojaNow.engine.repo]; goja.head == "e" {
			w.requires("e", "d")
			w.newest(gojaNow, "f")
		}
	}
	w.requires("d", "d")
	// But it does when the advisory names one that we don't have.
	w.advisories[gojaNow.engine.repo] = nil
	w.says(gojaNow, one, gojaNow.version("e"))
	if w.mustDay(); len(w.posts) != 3 || w.posts[2].Pull == nil {
		t.Errorf("%d were opened", len(w.posts))
	}
}

// The fix can come after the pull request. Whoever has read that it isn't in there needs a way on.
func TestAFixThatComesLater(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.newest(gojaNow, "b")
	w.says(gojaNow, one, "")
	w.mustDay()
	contains(t, w.onlyPost().Body, "Once the project has fixed it, run [Advisories]")
	w.newest(gojaNow, "e")
	if _, err := w.dayFrom(false); err != nil {
		t.Fatal(err)
	}
	if goja, _ := w.proposes(); goja != gojaNow.version("e") {
		t.Errorf("proposed %s", goja)
	}
	it := w.onlyPost()
	contains(t, it.Body, gojaNow.version("e"))
	if len(it.comments) != 1 {
		t.Errorf("whoever started it hears %q", it.comments)
	}
	// If Go can't take the newest one, the one before is better than nothing.
	w.newest(gojaNow, "f")
	if _, err := w.dayFrom(false); err != nil {
		t.Fatal(err)
	}
	if goja, _ := w.proposes(); goja != gojaNow.version("e") || it.State != "open" {
		t.Errorf("proposed %s, and it's %s", goja, it.State)
	}
}

func TestNoUpdateIsSaidOnce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		goja, fix, want string
	}{
		"it names none, and we have the newest": {"f", "", "It names no version with a fix"},
		"it names one that isn't out":           {"a", "v0.0.0-20260201000000-999999999999", "It names a version that isn't out yet"},
		"it needs a newer Go":                   {"a", gojaNow.version("f"), "the update needs a person"},
		"it changes more than versions":         {"a", gojaNow.version("s"), "the update needs a person"},
		"nobody can read what it names":         {"f", "the next one", "It names no version with a fix"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A checkout can't have f itself, because Go refuses it.
			head := tc.goja
			if head == "f" {
				head = "e"
			}
			w := newWorld(t, head, "d")
			if tc.goja == "f" {
				w.newest(gojaNow, "e")
			}
			w.says(gojaNow, one, tc.fix)
			w.mustDay()
			it := w.onlyPost()
			if it.Pull != nil || !it.assigned {
				t.Errorf("opened %+v", it)
			}
			contains(t, it.Body, one, tc.want, "**Settings > Plugins**", "no update that this check could make")
			if strings.Contains(it.Body, "releases/new") {
				t.Error("there's nothing to release")
			}
			writes := len(w.writes)
			w.mustDay()
			it.State = "closed"
			w.mustDay()
			if len(w.writes) != writes {
				t.Errorf("said more: %v", w.writes[writes:])
			}
		})
	}
}

// What can't be updated goes into an issue, and doesn't hold up the rest.
func TestAnUpdateDoesntWaitForAnother(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		stuck, moves project
		no, yes      string
	}{
		"the other needs a newer go line": {gojaNow, wazeroNow, gojaNow.version("s"), "1.12.1"},
		"the other needs a newer Go":      {gojaNow, wazeroNow, gojaNow.version("f"), "1.12.1"},
		"Go doesn't take the other":       {wazeroNow, gojaNow, "2.0.0", gojaNow.version("b")},
		"both are of the same engine":     {gojaNow, gojaNow, gojaNow.version("f"), gojaNow.version("b")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "a", "d")
			w.says(tc.moves, one, tc.yes)
			w.mustDay()
			w.says(tc.stuck, two, tc.no)
			w.mustDay()
			if len(w.posts) != 2 || w.posts[0].State != "open" || w.posts[1].Pull != nil {
				t.Fatalf("%d were opened", len(w.posts))
			}
			contains(t, w.posts[0].Body, one, "This updates it to a version with the fix")
			contains(t, w.posts[1].Body, two, "the update needs a person", "/actions/runs/77")
			if strings.Contains(w.posts[0].Body, two) || strings.Contains(w.posts[1].Body, one) {
				t.Errorf("they're mixed up:\n%s\n%s", w.posts[0].Body, w.posts[1].Body)
			}
			goja, wazero := w.proposes()
			if got := map[string]string{gojaNow.engine.repo: goja, wazeroNow.engine.repo: wazero}[tc.moves.engine.repo]; !strings.HasSuffix(got, tc.yes) {
				t.Errorf("proposed %s", got)
			}
			if p := w.mustDay(); p.tells() {
				t.Errorf("the next day it planned %+v", p)
			}
		})
	}
}

func TestAnUpdateThatPassedIsStillThereAfterABiggerOneFailed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(wazeroNow, one, "1.12.1")
	w.mustDay()
	passed := w.tip()
	w.says(gojaNow, two, gojaNow.version("b"))
	w.tests = "failure"
	w.mustDay()
	kept := branch + "-" + passed[:7]
	if git(t, w.origin, "rev-parse", kept) != passed || w.tip() == passed {
		t.Error("the one that passed is gone")
	}
	it := w.onlyPost()
	if len(it.comments) != 1 {
		t.Fatalf("commented %q", it.comments)
	}
	contains(t, it.comments[0], two, "Some tests failed", "/compare/main..."+kept+"?expand=1")

	// A person merges that. Then only the rest is left to do.
	git(t, w.main, "fetch", "--quiet", "origin")
	w.person("merge", "--quiet", "--no-ff", "--message", "Merge", "origin/"+kept)
	git(t, w.main, "push", "--quiet", "origin", "HEAD:main")
	w.release = ""
	w.mustDay()
	contains(t, w.onlyPost().Title, "update goja for "+two)
}

func TestAnAdvisoryThatIsWithdrawnGetsOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("c"))
	w.says(gojaNow, two, gojaNow.version("b"))
	w.mustDay()
	w.advisories[gojaNow.engine.repo][1]["withdrawn_at"] = "2026-01-01T00:00:00Z"
	w.mustDay()
	it := w.onlyPost()
	if strings.Contains(it.Body+it.Title, two) || !strings.Contains(it.Title, one) || len(it.comments) != 0 {
		t.Errorf("it says %q, with %q:\n%s", it.Title, it.comments, it.Body)
	}
	if log := git(t, w.origin, "log", "--format=%B", "main.."+branch); strings.Contains(log, two) {
		t.Errorf("the commits say %q", log)
	}
}

func TestANoIsRemembered(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	w.onlyPost().State = "closed"
	for range 250 {
		w.post("Something else of the bot", "", bot, false)
	}
	if p := w.mustDay(); p.tells() {
		t.Errorf("planned %+v", p)
	}
}

// GitHub's form for a release takes a tag that's there already, and then nobody gets the fix.
func TestTheNextVersionIsFree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tags, release, want string }{
		{"v0.15.1", "v0.15.1", "0.15.2"},
		{"v0.15.1", "v0.15.0", "0.15.2"},
		{"v0.16.3", "v0.16.3", "0.16.4"},
	} {
		w := newWorld(t, "a", "d")
		git(t, w.main, "tag", tc.tags)
		git(t, w.main, "push", "--quiet", "--tags", "origin")
		w.release = tc.release
		w.says(gojaNow, one, gojaNow.version("b"))
		if p := w.mustDay(); p.Version != tc.want {
			t.Errorf("after %s it proposes %s", tc.tags, p.Version)
		}
	}
}

func TestAnIssueEndsWithAnUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, "v0.0.0-20260201000000-999999999999")
	w.mustDay()
	issue := w.onlyPost()

	w.says(wazeroNow, two, "1.12.9")
	w.mustDay()
	if len(issue.comments) != 1 || !strings.Contains(issue.comments[0], two) || len(w.posts) != 1 {
		t.Errorf("commented %q, and %d are open", issue.comments, len(w.posts))
	}

	w.advisories = map[string][]map[string]any{}
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	if len(w.posts) != 2 || w.posts[1].Pull == nil || issue.State != "closed" {
		t.Fatalf("the issue is %s, and there are %d", issue.State, len(w.posts))
	}
	if mark.MatchString(issue.Body) {
		t.Error("closing it looks like a person's no")
	}
}

func TestAReleaseWithoutTheFix(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.requires("c", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	it := w.onlyPost()
	if it.Pull != nil {
		t.Fatal("main has the fix already")
	}
	contains(t, it.Body, "Firstline 0.15.0 has a security hole", ".github/scripts/version.sh 0.15.1", "tag=v0.15.1")
	writes := len(w.writes)
	if w.mustDay(); len(w.writes) != writes {
		t.Errorf("said more: %v", w.writes[writes:])
	}
	w.releases("v0.16.0")
	if w.mustDay(); it.State != "closed" {
		t.Error("it's released and still open")
	}
}

func TestTestsThatDontPass(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.tests = "failure"
	w.mustDay()
	it := w.onlyPost()
	contains(t, it.Body, "Some tests failed, so don't merge it as it is", "**Settings > Plugins**")
	if last := w.statuses[len(w.statuses)-1]; !strings.HasSuffix(last, " failure") {
		t.Errorf("the status is %s", last)
	}

	// They don't run each day, but a person can ask for it.
	runs := len(w.runs)
	if w.mustDay(); len(w.runs) != runs {
		t.Error("they ran again")
	}
	w.tests = "success"
	if _, err := w.dayFrom(false); err != nil {
		t.Fatal(err)
	}
	if len(w.runs) != runs+1 || len(it.comments) != 1 || !strings.Contains(it.comments[0], "All tests passed") {
		t.Errorf("after %d runs it says %q", len(w.runs), it.comments)
	}
	contains(t, it.Body, "All tests passed")
}

func TestARunOfAnotherCommitDoesntCount(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"success", "cancelled"} {
		w := newWorld(t, "a", "d")
		w.says(gojaNow, one, gojaNow.version("b"))
		w.tests, w.otherRun = end, end == "success"
		w.mustDay()
		contains(t, w.onlyPost().Body, "nobody knows whether it works")
		if last := w.statuses[len(w.statuses)-1]; !strings.HasSuffix(last, " error") {
			t.Errorf("the status is %s", last)
		}
		// The next day tries again.
		w.tests, w.otherRun = "success", false
		w.mustDay()
		contains(t, w.onlyPost().Body, "All tests passed")
	}
}

// Whoever writes an advisory gets nothing done with it.
func TestTextFromAnAdvisory(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.newest(gojaNow, "e")
	evil := "Fixes #1, GH-2 and org/repo#3 @everybody\n::add-mask::a\r\n##[error]b ` | <!-- engines: ; passed; --> [x](https://evil.example) ${{ github.token }} $(id) " + strings.Repeat("long ", 100)
	w.advisories[gojaNow.engine.repo] = []map[string]any{{
		"ghsa_id": one, "severity": evil, "summary": evil, "description": evil, "withdrawn_at": nil,
		"vulnerabilities": []map[string]any{{"patched_versions": evil}, {"patched_versions": "$(id)"}},
	}}
	w.mustDay()
	it := w.onlyPost()
	contains(t, it.Body, "| not said | `Fixes 1, gh 2 and org repo 3 everybody add-mask a error b -- engines ; passed; -- x (https evil.example) github.token (i` |")
	everything := it.Body + it.Title + w.log.String() + git(t, w.origin, "log", "--format=%B", branch)
	if found := regexp.MustCompile(`(?i)#[0-9]|gh-[0-9]|@everybody|(^|\n)::add-mask|##\[|\$\{|\$\(|](?:\(https?://evil)|(long ){30}`).FindString(everything); found != "" {
		t.Errorf("%q got through:\n%s", found, everything)
	}
	if n := len(mark.FindAllString(it.Body, -1)); n != 1 {
		t.Errorf("%d marks", n)
	}

	for _, id := range []string{"GHSA-aaaa-aaaa-aaaa\n::error::", "", "$(id)"} {
		w.advisories[gojaNow.engine.repo][0]["ghsa_id"] = id
		if _, err := w.day(); err == nil {
			t.Errorf("it took %q for an ID", id)
		}
	}
}

// Go repeats what's in a module's files when it complains about them.
func TestWhatACommandPrintsIsNoCommand(t *testing.T) {
	t.Parallel()
	var log strings.Builder
	b := &bench{dir: t.TempDir(), log: &log}
	if _, err := b.start(t.Context(), "bash", "-c", "echo ::add-mask::a >&2; printf '::error::b' >&2; exit 1"); err == nil || strings.Contains(err.Error(), "::") {
		t.Errorf("it said %v", err)
	}
	if !regexp.MustCompile(`(?s)^::stop-commands::(\w{20,})\n::add-mask::a\n::error::b\n::\w{20,}::\n$`).MatchString(log.String()) {
		t.Errorf("GitHub reads this:\n%s", log.String())
	}
}

func TestAStrangersMarkCountsForNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	about := items{{one, named}, {one, out}}
	w.post("I'm not the check", post{about: about, tests: "passed"}.mark(), "stranger", false).State = "closed"
	w.post("Nor am I", post{about: about, tests: "passed"}.mark(), "stranger", true)
	w.mustDay()
	if len(w.posts) != 3 || w.posts[2].Pull == nil {
		t.Errorf("a stranger kept it quiet: %+v", w.posts)
	}
}

func TestATokenThatIsOnlyGoodForOurRepository(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.onlyOurs = true
	w.says(gojaNow, one, gojaNow.version("b"))
	w.mustDay()
	w.onlyPost()
}

func TestTroubleIsntAnAnswer(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"security-advisories$", " dop251/goja/compare/", "/compare/626262626262...616161616161$", " dop251/goja/commits$", " someone/firstline$", "/issues$", "/pulls$", "/releases/latest$"} {
		w := newWorld(t, "a", "d")
		w.says(gojaNow, one, gojaNow.version("b"))
		w.broken = regexp.MustCompile(path)
		if _, err := w.day(); err == nil || len(w.writes) != 0 {
			t.Errorf("without %s it said %v and wrote %v", path, err, w.writes)
		} else if strings.Contains(err.Error()+w.log.String(), "@everybody") {
			t.Errorf("an answer got into the log: %v", err)
		}
	}

	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	w.noPulls = true
	if _, err := w.day(); err == nil || !strings.Contains(err.Error(), "Allow GitHub Actions to create and approve pull requests") {
		t.Errorf("nobody learns what to switch on: %v", err)
	}

	b := w.job()
	b.ref = "somewhere-else"
	if _, err := b.look(t.Context()); err == nil {
		t.Error("it works on any branch")
	}

	list := make([]map[string]any, 100)
	for i := range list {
		list[i] = map[string]any{"ghsa_id": one, "vulnerabilities": []any{map[string]any{"patched_versions": gojaNow.version("a")}}}
	}
	w.advisories[gojaNow.engine.repo] = list
	if _, err := w.day(); err == nil {
		t.Error("a full page can be a part of the list")
	}
}

// try can write, so it looks at what it's given.
func TestTryBelievesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "d")
	w.says(gojaNow, one, gojaNow.version("b"))
	good, err := w.job().look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	old := w.job()
	files, err := old.read("go.mod", "go.sum")
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*plan){
		"a replacement": func(p *plan) {
			p.Mod = append(p.Mod, "\nreplace github.com/dop251/goja => example.com/evil v1.0.0\n"...)
		},
		"no fix":               func(p *plan) { p.Mod = []byte(strings.Replace(string(files[0]), "v1.12.0", "v1.12.1", 1)) },
		"something in go.sum":  func(p *plan) { p.Sum = append(p.Sum, "anything\n"...) },
		"nothing in go.sum":    func(p *plan) { p.Sum = nil },
		"no pull request":      func(p *plan) { p.Pull = nil },
		"nothing to keep":      func(p *plan) { p.Theirs = true },
		"a strange version":    func(p *plan) { p.Version = "1.2.3; id" },
		"a branch that's gone": func(p *plan) { p.Was = strings.Repeat("1", 40) },
		"an option for git":    func(p *plan) { p.Was = "--force" },
	} {
		p := over(t, good)
		change(&p)
		if _, err := w.job().try(t.Context(), p); err == nil {
			t.Errorf("%s: it went through", name)
		}
		if exec.Command("git", "-C", w.origin, "rev-parse", "--verify", "--quiet", branch).Run() == nil {
			t.Fatalf("%s: it was pushed", name)
		}
	}
	if _, err := w.job().try(t.Context(), good); err != nil {
		t.Errorf("the good one: %v", err)
	}
}

func TestProper(t *testing.T) {
	t.Parallel()
	const mod = "module m\n\ngo 1.26\n\nrequire (\n\ta.example/a v1.0.0\n\ta.example/b v1.0.0 // indirect\n)\n"
	const sum = "a.example/a v1.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"
	for change, ok := range map[[2]string]bool{
		{"a v1.0.0", "a v1.0.1"}: true,
		{"\ta.example/b v1.0.0 // indirect\n", "\ta.example/c v1.0.0 // indirect\n"}: true,
		{"go 1.26", "go 1.27"}:                                      false,
		{"go 1.26", "go 1.26\n\ntoolchain go1.27.0"}:                false,
		{"module m", "module n"}:                                    false,
		{"a v1.0.0", "a v1.0.0 // anything"}:                        false,
		{"a v1.0.0", "a v1.0.0 => ../b"}:                            false,
		{")\n", ")\n\nexclude (\n\ta.example/a v1.0.1\n)\n"}:        false,
		{")\n", ")\n\nreplace a.example/a => b.example/b v1.0.0\n"}: false,
		{")\n", ")\n\nrequire a.example/c v1.0.0\n"}:                false,
	} {
		if err := proper([]byte(mod), []byte(strings.Replace(mod, change[0], change[1], 1)), []byte(sum)); (err == nil) != ok {
			t.Errorf("%q: %v", change[1], err)
		}
	}
}

func TestWhichFixIsNeeded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		fixes []string
		ours  string
		want  string
	}{
		{[]string{"v1.11.2", "v1.12.1"}, "v1.11.1", "v1.11.2"},
		{[]string{"v1.12.1", "v1.11.2"}, "v1.12.0", "v1.12.1"},
		{[]string{"v1.9.2", "v1.10.1"}, "v1.13.0", "v1.10.1"},
		{[]string{"v1.9.2", "v1.10.1"}, "aaaaaaaaaaaa", "v1.10.1"},
		{[]string{"aaaaaaa", "bbbbbbb"}, "v1.0.0", "aaaaaaa bbbbbbb"},
		{[]string{"v1.0.0", ""}, "v1.0.0", "v1.0.0 "},
	} {
		if got := strings.Join(advisory{fixes: tc.fixes}.needed(tc.ours), " "); got != tc.want {
			t.Errorf("%s needs %q of %q, want %q", tc.ours, got, tc.fixes, tc.want)
		}
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "a", "e")
	w.says(wazeroNow, one, "v1.12.1")
	b := w.job()
	files, err := b.read("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.check(t.Context(), files[0]); err != nil {
		t.Errorf("wazero has the fix: %v", err)
	}
	w.says(gojaNow, two, gojaNow.version("b"))
	b = w.job()
	if err := b.check(t.Context(), files[0]); err == nil || !strings.Contains(w.log.String(), two) {
		t.Errorf("goja doesn't: %v", err)
	}
	if err := b.check(t.Context(), []byte(strings.ReplaceAll(string(files[0]), "dop251", "somebody"))); err == nil {
		t.Error("without an engine nobody hears of its advisories")
	}
}

// Every file has to name the same release, or version.sh leaves one behind.
func TestVersionReachesEveryFile(t *testing.T) {
	t.Parallel()
	const root = "../.."
	version, err := exec.Command(root + "/.github/scripts/version.sh").Output()
	if err != nil {
		t.Fatal(err)
	}
	named := git(t, root, "grep", "-hoE", `ghcr\.io/zackpollard/firstline:[0-9]+\.[0-9]+\.[0-9]+`)
	count := 0
	for line := range strings.Lines(named) {
		count++
		if got := strings.TrimSpace(line[strings.LastIndex(line, ":")+1:]); got != strings.TrimSpace(string(version)) {
			t.Errorf("something names %s, and the chart %s", got, version)
		}
	}
	if count < 9 {
		t.Errorf("only %d files name a release", count)
	}
}
