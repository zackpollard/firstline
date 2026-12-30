package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"
)

// A result is what try hands over.
type result struct {
	Commit string `json:"commit"`
	Run    int64  `json:"run"`
	Tests  string `json:"tests"` // passed, failed, or unknown
	Kept   string `json:"kept"`  // a branch with what this one had before
}

var hash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// try is allowed to write, so it believes nothing: what it commits is two files that differ from ours
// in versions only, and what version.sh makes of the rest. It runs nothing of an engine.
func (b *bench) try(ctx context.Context, p plan) (r result, err error) {
	ours, err := b.read("go.mod")
	if err != nil {
		return r, err
	}
	if err := proper(ours[0], p.Mod, p.Sum); err != nil {
		return r, err
	}
	if len(p.Pull) == 0 || (p.Was != "" || p.Theirs || p.Passed) && !hash.MatchString(p.Was) {
		return r, errors.New("this isn't a plan for a pull request")
	}
	if lacks, err := b.lacks(ctx, p.Mod, p.Pull); err != nil {
		return r, err
	} else if lacks != "" {
		return r, fmt.Errorf("the update doesn't have the fix for %s", lacks)
	}

	title, err := b.title(ctx, p.Pull)
	if err != nil {
		return r, err
	}
	if err := b.write([][]byte{p.Mod, p.Sum}); err != nil {
		return r, err
	}
	if err := b.commit(ctx, title+"\n\n"+p.Pull.ids()); err != nil {
		return r, err
	}
	if err := b.number(ctx, p.Version); err != nil {
		return r, err
	}
	if changed, err := b.git(ctx, "status", "--porcelain"); err != nil {
		return r, err
	} else if changed != "" {
		if err := b.commit(ctx, "chore: release "+p.Version); err != nil {
			return r, err
		}
	}
	if r.Commit, err = b.git(ctx, "rev-parse", "HEAD"); err != nil {
		return r, err
	}
	if p.Theirs {
		if err := b.keep(ctx, p, &r); err != nil {
			return r, fmt.Errorf("somebody has worked on %s for a pull request that's closed, and this can't put it on another branch. Do that yourself, or delete it", branch)
		}
	}
	to := "refs/heads/" + branch
	if _, err := b.git(ctx, "push", "--quiet", "--force-with-lease="+to+":"+p.Was, "origin", "HEAD:"+to); err != nil {
		return r, err
	}

	// Until the tests are through, whoever looks at the pull request sees this, whatever its text says.
	if err := b.status(ctx, r, "pending", "The tests are running"); err != nil {
		return r, err
	}
	// What a workflow pushes or opens starts no other one, and a dispatch does. But a pull request
	// doesn't show a run that was started like this, so its result goes there as a status. A second
	// dispatch cancels the first, so asking again does no harm.
	var started struct {
		Run int64 `json:"workflow_run_id"`
	}
	if err := b.hub.again(ctx, http.MethodPost, b.repo+"/actions/workflows/ci.yml/dispatches", map[string]string{"ref": branch}, &started); err != nil {
		return r, err
	}
	if r.Run = started.Run; r.Run == 0 {
		return r, errors.New("GitHub didn't say which run has the tests")
	}
	r.Tests = b.watch(ctx, r)
	b.say("Tests of %s: %s", r.Commit, r.Tests)
	switch r.Tests {
	case "passed":
		err = b.status(ctx, r, "success", "Everything passed")
	case "failed":
		err = b.status(ctx, r, "failure", "Something failed")
		if err == nil && p.Passed {
			err = b.keep(ctx, p, &r)
		}
	default:
		err = b.status(ctx, r, "error", "Nobody knows how the tests ended")
	}
	return r, err
}

// keep gives what the branch had before a branch of its own.
func (b *bench) keep(ctx context.Context, p plan, r *result) error {
	r.Kept = branch + "-" + p.Was[:7]
	_, err := b.git(ctx, "push", "--quiet", "origin", p.Was+":refs/heads/"+r.Kept)
	return err
}

func (b *bench) commit(ctx context.Context, message string) error {
	_, err := b.git(ctx, "-c", "user.name="+bot, "-c", "user.email="+mail, "commit", "--quiet", "--all", "--message", message)
	return err
}

// status says on the commit how the tests go. The last one counts, so saying it twice does no harm.
func (b *bench) status(ctx context.Context, r result, state, text string) error {
	return b.hub.again(ctx, http.MethodPost, b.repo+"/statuses/"+r.Commit, map[string]string{
		"state": state, "description": text, "context": "CI for this commit", "target_url": b.runURL(r.Run),
	}, nil)
}

// runURL is the address of a run of the tests, or of this one before there is any.
func (b *bench) runURL(run int64) string {
	if run == 0 {
		return b.site + "/" + b.repo + "/actions/runs/" + b.run
	}
	return fmt.Sprintf("%s/%s/actions/runs/%d", b.site, b.repo, run)
}

// watch waits for the end of a run. It only counts if it was about this very commit.
func (b *bench) watch(ctx context.Context, r result) string {
	ctx, stop := context.WithTimeout(ctx, b.patience)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return "unknown"
		case <-time.After(b.pause):
		}
		var run struct {
			Commit     string `json:"head_sha"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		}
		if b.hub.get(ctx, fmt.Sprintf("%s/actions/runs/%d", b.repo, r.Run), &run) != nil {
			continue
		}
		switch {
		case run.Commit != r.Commit:
			return "unknown"
		case run.Status != "completed":
		case run.Conclusion == "success":
			return "passed"
		case run.Conclusion == "failure" || run.Conclusion == "timed_out" || run.Conclusion == "startup_failure":
			return "failed"
		default:
			return "unknown"
		}
	}
}
