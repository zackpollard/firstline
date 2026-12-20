package runner

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func TestClaimAndResultSurviveRestart(t *testing.T) {
	clk := clock.NewFake(time.Unix(500, 0))
	dir := t.TempDir()
	open := func() *state {
		s, err := openState(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if _, err := openState(dir); err == nil {
		t.Fatal("concurrent runner allowed")
	}
	key, priv, _ := ed25519.GenerateKey(rand.Reader)
	s.ID = "host"
	s.CoreKey = key
	c := runnerproto.Call{ID: "one", Tool: "disk_usage", Class: domain.ClassRead, Args: []byte("{}"), Deadline: clk.Now().Add(time.Minute)}
	c.Sign(priv, s.ID)
	forged := c
	forged.Tool = "docker_restart"
	if ok, err := s.claim(forged, clk.Now()); ok || err != nil {
		t.Fatal("accepted forgery")
	}
	if ok, err := s.claim(c, clk.Now()); !ok || err != nil {
		t.Fatal(err)
	}
	s.dir.Close()
	s = open()
	if ok, err := s.claim(c, clk.Now()); ok || err != nil {
		t.Fatal("ran a call again after crash")
	}
	result := runnerproto.Result{ID: c.ID, Output: "success"}
	if err := s.record(result); err != nil {
		t.Fatal(err)
	}
	s.dir.Close()
	s = open()
	if p := s.pending(); len(p) != 1 || p[0] != result {
		t.Fatal(p)
	}
	if err := s.ack(c.ID); err != nil {
		t.Fatal(err)
	}
	s.dir.Close()
	s = open()
	defer s.dir.Close()
	if len(s.pending()) != 0 {
		t.Fatal("ack lost")
	}
	if ok, _ := s.claim(c, clk.Now()); ok {
		t.Fatal("ack permitted replay")
	}
	c.ID = "two"
	c.Sign(priv, s.ID)
	clk.Advance(2 * time.Minute)
	if ok, _ := s.claim(c, clk.Now()); ok {
		t.Fatal("stale call accepted")
	}
	c.ID = "three"
	c.Deadline = clk.Now().Add(time.Minute)
	c.Sign(priv, s.ID)
	if ok, err := s.claim(c, clk.Now()); !ok || err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Seen["one"]; !ok {
		t.Fatal("seen ID forgotten too early")
	}
	entries, _ := os.ReadDir(dir)
	info, _ := os.Stat(filepath.Join(dir, "runner.json"))
	if len(entries) != 1 || info.Mode().Perm() != 0600 {
		t.Fatal(entries, info)
	}
}

func TestConfigurationSources(t *testing.T) {
	for _, url := range []string{"http://example.org", "https://user:pw@example.org", "ftp://host", "ws://host"} {
		if _, err := serverURL(url); err == nil {
			t.Fatal(url)
		}
	}
	if got, err := serverURL("wss://core.example/runner/ws"); err != nil || got != "https://core.example" {
		t.Fatal(got, err)
	}
	for i := range 20 {
		wait := backoff(i)
		if wait < time.Second || wait > time.Minute {
			t.Fatal(wait)
		}
	}
	for _, tokens := range [][]string{{"", ""}, {"two", "sources"}} {
		env := map[string]string{"FIRSTLINE_RUNNER_URL": "https://example.org", "FIRSTLINE_RUNNER_DATA": t.TempDir(), "FIRSTLINE_RUNNER_TOKEN": tokens[0], "FIRSTLINE_RUNNER_TOKEN_FILE": tokens[1]}
		if err := Main(context.Background(), nil, func(k string) (string, bool) { v, ok := env[k]; return v, ok }, nil); err == nil {
			t.Fatal("accepted invalid token settings")
		}
	}
}

func TestOnlyValidCallsReachHost(t *testing.T) {
	clk := clock.NewFake(time.Unix(1000, 0))
	data := t.TempDir()
	h := testHost(t, "")
	action := filepath.Join(h.root, "action")
	count := filepath.Join(h.root, "count")
	put(t, action, "#!/bin/sh\necho ran >> \"$1\"\necho token=hidden\n")
	if err := os.Chmod(action, 0700); err != nil {
		t.Fatal(err)
	}
	put(t, h.configFile, "scripts:\n  fixed:\n    class: operate\n    command: ["+action+", "+count+"]\n")
	pk, sk, _ := ed25519.GenerateKey(rand.Reader)
	open := func() *client {
		s, err := openState(data)
		if err != nil {
			t.Fatal(err)
		}
		return &client{host: h, clock: clk, state: s, ready: make(chan struct{}, 1), slots: make(chan struct{}, 1)}
	}
	c := open()
	c.state.ID = "host"
	c.state.CoreKey = pk
	call := runnerproto.Call{ID: "work", Tool: "script_fixed", Class: domain.ClassOperate, Args: []byte("{}"), Deadline: clk.Now().Add(time.Minute)}
	call.Sign(sk, "host")
	forged := call
	forged.ID = "tampered"
	late := call
	late.ID = "late"
	late.Deadline = clk.Now().Add(-time.Second)
	late.Sign(sk, "host")
	for _, msg := range []runnerproto.Call{forged, late, call, call} {
		if err := c.start(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	c.workers.Wait()
	c.state.dir.Close()
	fresh := open()
	defer fresh.state.dir.Close()
	if err := fresh.start(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	fresh.workers.Wait()
	b, err := os.ReadFile(count)
	if err != nil || string(b) != "ran\n" {
		t.Fatalf("script executions %q: %v", b, err)
	}
	results := fresh.state.pending()
	if len(results) != 1 || results[0].ID != "work" || results[0].Output != "token=[redacted]\n" {
		t.Fatal(results)
	}
}
