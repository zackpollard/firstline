package claudecode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

func TestStatusAsksSeldom(t *testing.T) {
	f := newFixture(t, script{SignedIn: true})
	clk := clock.NewFake(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	f.engine.clock = clk
	for range 3 {
		st := f.engine.Status(context.Background())
		if !st.Installed || !st.SignedIn || st.SignInMethod != "account" || st.Version != "2.1.353" || st.Problem != "" {
			t.Fatalf("got %+v", st)
		}
	}
	if v, a := len(f.calls("--version")), len(f.calls("auth")); v != 1 || a != 1 {
		t.Errorf("asked for the version %d times and the sign-in %d times", v, a)
	}
	f.script(script{SignedIn: false})
	clk.Advance(signedInFor)
	if st := f.engine.Status(context.Background()); st.SignedIn {
		t.Error("never noticed that the sign-in ended")
	}
	f.script(script{SignedIn: true})
	clk.Advance(2 * time.Second) // about as long as going back to the page takes
	if st := f.engine.Status(context.Background()); !st.SignedIn {
		t.Error("signing in should show up soon")
	}
}

func TestAPlanLimitShowsInTheStatusUntilItResets(t *testing.T) {
	f := newFixture(t, script{SignedIn: true})
	clk := clock.NewFake(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	f.engine.clock = clk
	f.engine.Status(context.Background())
	f.engine.status.refusal.Learn(planLimit(clk.Now().Add(time.Hour)), clk.Now(), clk.Now().Add(time.Hour))
	if st := f.engine.Status(context.Background()); !strings.Contains(st.Problem, "resets on 20 December at 13:00 UTC") {
		t.Errorf("got %+v", st)
	}
	// A key of the operator's own has nothing to do with the plan.
	f.engine.c.Secrets = secrets{"anthropic_api_key": "sk-ant-new"}
	if st := f.engine.Status(context.Background()); st.Problem != "" {
		t.Errorf("the problem outlived the sign-in: %+v", st)
	}
	f.engine.c.Secrets = secrets{}
	f.engine.Status(context.Background())
	f.engine.status.refusal.Learn(planLimit(clk.Now().Add(time.Hour)), clk.Now(), clk.Now().Add(time.Hour))
	clk.Advance(time.Hour)
	if st := f.engine.Status(context.Background()); st.Problem != "" {
		t.Errorf("the problem outlived the limit: %+v", st)
	}
}

func TestInstall(t *testing.T) {
	f := newFixture(t, script{})
	bin := f.engine.paths().bin
	must(t, os.Remove(bin))
	body := "#!/bin/bash\necho \"installing $1 into $HOME\"\nmkdir -p \"$HOME/.local/bin\"\nprintf '#!/bin/sh\\n' > \"$HOME/.local/bin/claude\"\nchmod +x \"$HOME/.local/bin/claude\"\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	f.engine.installer = srv.URL
	must(t, f.engine.Install(context.Background()))
	if _, ok := f.engine.paths().find(); !ok {
		t.Error("it isn't there")
	}
	running, log := f.engine.install.snapshot()
	if home := filepath.Join(f.engine.c.DataDir, "claude"); running || !strings.Contains(log, "installing 2.1.353 into "+home) {
		t.Errorf("running %v, log %q", running, log)
	}

	must(t, os.Remove(bin))
	body = "echo 'no space left on device'; exit 1\n"
	if err := f.engine.Install(context.Background()); err == nil {
		t.Error("a failed installer counts as success")
	}
	if _, log := f.engine.install.snapshot(); !strings.Contains(log, "no space left on device") || !strings.Contains(log, "The installation failed") {
		t.Errorf("got log %q", log)
	}

	body = "true\n"
	if err := f.engine.Install(context.Background()); err == nil {
		t.Error("an installer that installed nothing counts as success")
	}

	f.engine.c.Bin = "/usr/local/bin/claude"
	if err := f.engine.Install(context.Background()); err == nil {
		t.Error("installed beside the operator's own")
	}
}

func TestOneInstallAtATime(t *testing.T) {
	f := newFixture(t, script{})
	if _, ok := f.engine.install.begin(); !ok {
		t.Fatal("can't begin")
	}
	if st := f.engine.Status(context.Background()); !st.Installing {
		t.Error("the status doesn't show it")
	}
	if err := f.engine.Install(context.Background()); err == nil {
		t.Error("installed twice at once")
	}
}

func TestTheClaudeCommand(t *testing.T) {
	f := newFixture(t, script{})
	lookup := func(name string) (string, bool) {
		if name == "FIRSTLINE_DATA_DIR" {
			return f.engine.c.DataDir, true
		}
		return "", false
	}
	t.Setenv("TERM", "xterm")
	t.Setenv("FIRSTLINE_SECRET_KEY", "must not leak")
	path, argv, env, err := command([]string{"login"}, lookup)
	must(t, err)
	home := filepath.Join(f.engine.c.DataDir, "claude")
	if path != filepath.Join(home, ".local", "bin", "claude") || !slices.Equal(argv, []string{"claude", "auth", "login"}) {
		t.Errorf("got %s %q", path, argv)
	}
	for _, want := range []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + home + "/.claude", "TERM=xterm"} {
		if !slices.Contains(env, want) {
			t.Errorf("its environment lacks %s", want)
		}
	}
	if slices.Contains(env, "FIRSTLINE_SECRET_KEY=must not leak") {
		t.Error("our own settings reached it")
	}
	if _, argv, _, err = command([]string{"doctor"}, lookup); err != nil || !slices.Equal(argv, []string{"claude", "doctor"}) {
		t.Errorf("got %q, %v", argv, err)
	}

	must(t, os.Remove(path))
	if _, _, _, err := command([]string{"login"}, lookup); err == nil || !strings.Contains(err.Error(), "isn't installed yet") {
		t.Errorf("got %v", err)
	}
}

var _ engines.Installer = (*Engine)(nil)
