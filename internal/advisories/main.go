// Command advisories asks the two projects whose engines run plugins for their security advisories,
// because no scanner reports them, and gets an update to whoever releases Firstline. It isn't part of
// the binary.
//
//	go run ./internal/advisories check [go.mod]
//
// fails if a version might not have a fix. Anybody can run it. The rest belongs to the workflow
// "Advisories". Each step is a job, so that none has more rights than it needs, and none of them runs
// an updated engine:
//
//	look   reads only. Decides what there is to do, and makes the new go.mod and go.sum.
//	try    puts them on a branch and has the workflow "CI" test it, whose token can only read.
//	tell   opens or changes the pull request, or an issue if there's no update.
//
// What an advisory says is a stranger's text. Only engines.go reads it, and lets through what can't do
// any harm. Nothing else of it gets into a command, an expression, a log or a pull request.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// A bench is what every step works with: a checkout of Firstline, and its repository on GitHub.
type bench struct {
	dir     string
	env     []string // of the commands that it runs
	repo    string   // owner/name
	site    string   // where people look at it
	ref     string   // the branch that the workflow runs on
	run     string   // the number of the workflow's run
	byClock bool     // not started by a person
	hub     *github
	log     io.Writer
	known   map[string][]advisory

	pause, patience time.Duration // while the tests run
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "::error::%s\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	b := &bench{
		dir: ".",
		// Go must not fetch another Go because a module asks for one. That's more than a new version.
		env:  append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=-mod=mod"),
		repo: os.Getenv("GITHUB_REPOSITORY"), site: env("GITHUB_SERVER_URL", "https://github.com"),
		ref: os.Getenv("GITHUB_REF_NAME"), run: os.Getenv("GITHUB_RUN_ID"), byClock: os.Getenv("GITHUB_EVENT_NAME") == "schedule",
		hub: &github{
			api: env("GITHUB_API_URL", "https://api.github.com"), token: os.Getenv("GITHUB_TOKEN"),
			client: &http.Client{Timeout: time.Minute}, wait: 2 * time.Second,
		},
		log: os.Stderr, known: map[string][]advisory{}, pause: 30 * time.Second, patience: 90 * time.Minute,
	}
	if len(args) == 0 {
		return errors.New("say check, look, try or tell")
	}
	if args[0] == "check" {
		file := "go.mod"
		if len(args) > 1 {
			file = args[1]
		}
		mod, err := os.ReadFile(filepath.Clean(file))
		if err != nil {
			return err
		}
		return b.check(ctx, mod)
	}
	if b.repo == "" {
		return errors.New("GITHUB_REPOSITORY doesn't say which repository this is")
	}
	var p plan
	var r result
	if args[0] != "look" {
		if err := json.Unmarshal([]byte(os.Getenv("PLAN")), &p); err != nil {
			return errors.New("PLAN isn't what look has made")
		}
	}
	switch args[0] {
	case "look":
		p, err := b.look(ctx)
		if err != nil {
			return err
		}
		return output(map[string]any{"plan": p, "try": p.Try, "tell": p.tells()})
	case "try":
		r, err := b.try(ctx, p)
		if err != nil {
			return err
		}
		return output(map[string]any{"result": r})
	case "tell":
		if text := os.Getenv("RESULT"); text != "" {
			if err := json.Unmarshal([]byte(text), &r); err != nil {
				return errors.New("RESULT isn't what try has made")
			}
		}
		return b.tell(ctx, p, r)
	}
	return errors.New("say check, look, try or tell")
}

func (b *bench) say(format string, args ...any) { _, _ = fmt.Fprintf(b.log, format+"\n", args...) }

// output hands something to the next job. JSON has no line breaks, so each stays one value.
func output(values map[string]any) error {
	out := io.Writer(os.Stdout)
	if name := os.Getenv("GITHUB_OUTPUT"); name != "" {
		f, err := os.OpenFile(filepath.Clean(name), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	for name, value := range values {
		text, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "%s=%s\n", name, text); err != nil {
			return err
		}
	}
	return nil
}

func env(name, otherwise string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return otherwise
}
