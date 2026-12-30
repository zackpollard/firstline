package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type github struct {
	api, token string
	client     *http.Client
	wait       time.Duration // before asking again
}

var (
	errNotThere   = errors.New("GitHub doesn't have that")
	errNotNow     = errors.New("GitHub didn't answer")
	errNotAllowed = errors.New("GitHub answered 403")
)

// public gets something of another project, which anybody may read. The token of a workflow is for its own
// repository, and the documentation leaves open whether it may read everything that's public.
func (g *github) public(ctx context.Context, path string, into any) error {
	err := g.get(ctx, path, into)
	if errors.Is(err, errNotAllowed) && g.token != "" {
		nobody := *g
		nobody.token = ""
		return nobody.get(ctx, path, into)
	}
	return err
}

func (g *github) get(ctx context.Context, path string, into any) error {
	return g.again(ctx, http.MethodGet, path, nil, into)
}

// again is for what does no harm twice. It asks again if GitHub can't answer right now.
func (g *github) again(ctx context.Context, method, path string, body, into any) (err error) {
	patiently(ctx, g.wait, func() bool {
		err = g.send(ctx, method, path, body, into)
		return !errors.Is(err, errNotNow)
	})
	return err
}

// patiently does something until it's done, at most five times, with longer and longer breaks.
func patiently(ctx context.Context, wait time.Duration, do func() (done bool)) {
	for i := time.Duration(1); !do() && i < 5; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(i * i * wait):
		}
	}
}

// send asks once, because asking twice could open two of something. Its errors say nothing of the
// answer: that can have a stranger's words in it.
func (g *github) send(ctx context.Context, method, path string, body, into any) error {
	payload := io.Reader(http.NoBody)
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(text)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.api+"/repos/"+path, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	res, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w to %s %s", errNotNow, method, path)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 50<<20))
	switch {
	case err != nil || res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("%w to %s %s, and said %d", errNotNow, method, path, res.StatusCode)
	case res.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: %s %s", errNotThere, method, path)
	case res.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w to %s %s", errNotAllowed, method, path)
	case res.StatusCode > 299:
		return fmt.Errorf("GitHub answered %d to %s %s", res.StatusCode, method, path)
	}
	if into != nil && json.Unmarshal(answer, into) != nil {
		return fmt.Errorf("nobody can read GitHub's answer to %s %s", method, path)
	}
	return nil
}
