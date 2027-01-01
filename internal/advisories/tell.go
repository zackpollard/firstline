package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// tell writes to people. GitHub sends a mail for a new pull request, a new issue and a comment, and
// none for a text that changes. So each thing is said once, and only what's new gets a comment.
func (b *bench) tell(ctx context.Context, p plan, r result) error {
	if len(p.Pull) > 0 {
		if err := b.tellPull(ctx, p, r); err != nil {
			return err
		}
	}
	if len(p.Issue) > 0 {
		if err := b.tellIssue(ctx, p); err != nil {
			return err
		}
	}
	for _, number := range p.Over {
		if err := b.finish(ctx, number); err != nil {
			return err
		}
	}
	return nil
}

func (b *bench) tellPull(ctx context.Context, p plan, r result) error {
	var was post
	if p.PullNumber != 0 {
		var err error
		if was, err = b.post(ctx, p.PullNumber); err != nil {
			return err
		}
	}
	now := post{about: p.Pull, tests: r.Tests, commit: r.Commit}
	if !p.Try {
		text, err := b.text(ctx, "theirs", p, r, p.Pull)
		if err != nil {
			return err
		}
		if err := b.comment(ctx, p.PullNumber, text); err != nil {
			return err
		}
		now.tests, now.commit = was.tests, was.commit
		return b.remark(ctx, p.PullNumber, now.mark())
	}

	if r.Commit == "" || r.Tests == "" {
		return errors.New("nobody has tested the update")
	}
	title, err := b.title(ctx, p.Pull)
	if err != nil {
		return err
	}
	text, err := b.text(ctx, "pull", p, r, p.Pull)
	if err != nil {
		return err
	}
	text += "\n" + now.mark() + "\n"
	if p.PullNumber == 0 {
		var opened struct{ Number int }
		err := b.hub.send(ctx, http.MethodPost, b.repo+"/pulls", map[string]string{"title": title, "head": branch, "base": p.Base, "body": text}, &opened)
		if err != nil {
			return fmt.Errorf("%w. Is \"Allow GitHub Actions to create and approve pull requests\" on, under Settings > Actions > General?", err)
		}
		b.say("Opened pull request %d", opened.Number)
		b.assign(ctx, opened.Number)
		return nil
	}
	// The comment goes first. Once the text has the new mark, nobody would say this again.
	news := p.Pull.news(was.about)
	if len(news) > 0 || was.tests != r.Tests || !b.byClock {
		comment, err := b.text(ctx, "changed", p, r, news)
		if err != nil {
			return err
		}
		if err := b.comment(ctx, p.PullNumber, comment); err != nil {
			return err
		}
	}
	return b.hub.again(ctx, http.MethodPatch, fmt.Sprintf("%s/pulls/%d", b.repo, p.PullNumber), map[string]string{"title": title, "body": text}, nil)
}

func (b *bench) tellIssue(ctx context.Context, p plan) error {
	title := "A security hole in an engine for plugins, and no update for it yet"
	if len(p.Issue.only(release)) == len(p.Issue) {
		title = "A fix for an engine for plugins waits for a release"
	}
	text, err := b.text(ctx, "issue", p, result{}, p.Issue)
	if err != nil {
		return err
	}
	content := map[string]string{"title": title, "body": text + "\n" + post{about: p.Issue}.mark() + "\n"}
	if p.IssueNumber == 0 {
		var opened struct{ Number int }
		if err := b.hub.send(ctx, http.MethodPost, b.repo+"/issues", content, &opened); err != nil {
			return err
		}
		b.say("Opened issue %d", opened.Number)
		b.assign(ctx, opened.Number)
		return nil
	}
	was, err := b.post(ctx, p.IssueNumber)
	if err != nil {
		return err
	}
	if news := p.Issue.news(was.about); len(news) > 0 { // first, as above
		comment, err := b.text(ctx, "more", p, result{}, news)
		if err != nil {
			return err
		}
		if err := b.comment(ctx, p.IssueNumber, comment); err != nil {
			return err
		}
	}
	return b.hub.again(ctx, http.MethodPatch, b.issue(p.IssueNumber), content, nil)
}

// finish closes what this has opened, and says so. The mark goes, or it would look like somebody's no.
// It's all one request, because half of it would leave something open that nobody knows any more.
func (b *bench) finish(ctx context.Context, number int) error {
	body, err := b.body(ctx, number)
	if err != nil {
		return err
	}
	return b.hub.again(ctx, http.MethodPatch, b.issue(number), map[string]string{
		"state": "closed",
		"body":  "**This is over.** Either there's an update now, or the fix is out, or the advisory has changed.\n\n" + unmarked(body),
	}, nil)
}

// issue is the path of an issue. A pull request has one too.
func (b *bench) issue(number int) string { return fmt.Sprintf("%s/issues/%d", b.repo, number) }

func (b *bench) body(ctx context.Context, number int) (string, error) {
	var it struct{ Body string }
	err := b.hub.get(ctx, b.issue(number), &it)
	return it.Body, err
}

// post reads what this has said last. Without a mark that's nothing.
func (b *bench) post(ctx context.Context, number int) (post, error) {
	body, err := b.body(ctx, number)
	it, _ := readPost(number, body)
	return it, err
}

func unmarked(body string) string {
	return strings.TrimSpace(mark.ReplaceAllLiteralString(body, ""))
}

// remark changes the mark and leaves the rest, which somebody may have edited.
func (b *bench) remark(ctx context.Context, number int, to string) error {
	body, err := b.body(ctx, number)
	if err != nil {
		return err
	}
	return b.hub.again(ctx, http.MethodPatch, b.issue(number), map[string]string{"body": unmarked(body) + "\n\n" + to}, nil)
}

func (b *bench) comment(ctx context.Context, number int, text string) error {
	return b.hub.send(ctx, http.MethodPost, b.issue(number)+"/comments", map[string]string{"body": text}, nil)
}

// assign makes sure of the mail, because not everybody watches their repositories. An organization
// can't be assigned, and that isn't worth failing for.
func (b *bench) assign(ctx context.Context, number int) {
	owner, _, _ := strings.Cut(b.repo, "/")
	if err := b.hub.send(ctx, http.MethodPost, b.issue(number)+"/assignees", map[string][]string{"assignees": {owner}}, nil); err != nil {
		b.say("Nobody is assigned: %s", err)
	}
}
