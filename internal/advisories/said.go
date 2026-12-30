package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// An item is an advisory and what became of it.
type item struct{ id, kind string }

// items are written as "GHSA-…:named GHSA-…:out", from job to job and in what this has opened.
type items []item

func (list items) String() string {
	var words []string
	for _, it := range list {
		words = append(words, it.id+":"+it.kind)
	}
	slices.Sort(words)
	return strings.Join(words, " ")
}

func (list items) ids() string {
	var words []string
	for _, it := range list {
		words = append(words, it.id)
	}
	slices.Sort(words)
	return strings.Join(words, "\n")
}

func (list items) MarshalText() ([]byte, error) { return []byte(list.String()), nil } //nolint:unparam // an interface wants the error

func (list *items) UnmarshalText(text []byte) error {
	*list = nil
	for word := range strings.FieldsSeq(string(text)) {
		id, kind, _ := strings.Cut(word, ":")
		if !advisoryID.MatchString(id) || !slices.Contains([]string{named, newest, out, none, byHand, release}, kind) {
			return errors.New("this isn't a list of advisories")
		}
		*list = append(*list, item{id, kind})
	}
	return nil
}

func (list items) only(kinds ...string) items {
	return slices.DeleteFunc(slices.Clone(list), func(it item) bool { return !slices.Contains(kinds, it.kind) })
}

// news is what a person who has heard the other list doesn't know. Whoever said no to an update doesn't
// want to hear that there's none, or why. The other way round they do.
func (list items) news(heard items) items {
	rank := map[string]int{out: 1, none: 1, byHand: 1, newest: 2, named: 3}
	return slices.DeleteFunc(slices.Clone(list), func(it item) bool {
		return slices.ContainsFunc(heard, func(h item) bool {
			return h.id == it.id && (h.kind == it.kind || rank[it.kind] > 0 && rank[it.kind] <= rank[h.kind])
		})
	})
}

// What this opens ends with such a mark. It says what it's about, how the tests went, and of which commit.
var mark = regexp.MustCompile(`<!-- engines: ([A-Za-z0-9: -]*); ([a-z]*); ([0-9a-f]*) -->`)

// A post is a pull request or an issue that this has opened.
type post struct {
	number int
	about  items
	tests  string
	commit string // that was tested
}

func (p post) mark() string {
	return "<!-- engines: " + p.about.String() + "; " + p.tests + "; " + p.commit + " -->"
}

func readPost(number int, body string) (p post, ok bool) {
	p.number = number
	all := mark.FindAllStringSubmatch(body, -1)
	if len(all) == 0 {
		return p, false
	}
	last := all[len(all)-1]
	if p.about.UnmarshalText([]byte(last[1])) != nil {
		return post{number: number}, false
	}
	p.tests, p.commit = last[2], last[3]
	return p, true
}

// posts are what's open, and what people don't want to hear again. That's what they closed: whatever
// this closes itself loses its mark. A merged guess counts too, because nothing says whether it helped.
type posts struct {
	pull, issue post
	refused     items
	merged      map[string]int // the pull request of each merged guess
}

func (b *bench) said(ctx context.Context) (posts, error) {
	all := posts{merged: map[string]int{}}
	// GitHub allows one open pull request for a branch, so whatever is open there is the one to go on with.
	// It may have lost its mark, or a person opened it. That takes the right to push here.
	var pulls []struct {
		Number int
		Body   string
	}
	owner, _, _ := strings.Cut(b.repo, "/")
	if err := b.hub.get(ctx, b.repo+"/pulls?state=open&head="+owner+":"+branch, &pulls); err != nil {
		return all, err
	}
	if len(pulls) > 0 {
		all.pull, _ = readPost(pulls[0].Number, pulls[0].Body)
	}
	for page := 1; ; page++ {
		var answer []struct {
			Number      int
			State, Body string
			User        struct{ Login string }
			Pull        *struct {
				Merged *string `json:"merged_at"`
			} `json:"pull_request"`
		}
		err := b.hub.get(ctx, fmt.Sprintf("%s/issues?state=all&creator=github-actions%%5Bbot%%5D&per_page=100&page=%d", b.repo, page), &answer)
		if err != nil {
			return all, err
		}
		for _, it := range answer {
			p, ok := readPost(it.Number, it.Body)
			// Anybody can write such a mark into an issue of their own.
			if !ok || it.User.Login != bot {
				continue
			}
			switch {
			case it.State != "open" && it.Pull != nil && it.Pull.Merged != nil:
				for _, guess := range p.about.only(newest) {
					all.refused = append(all.refused, guess)
					all.merged[guess.id] = max(all.merged[guess.id], it.Number)
				}
			case it.State != "open":
				all.refused = append(all.refused, p.about...)
			case it.Pull == nil && all.issue.number == 0:
				all.issue = p
			}
		}
		if len(answer) < 100 {
			return all, nil
		}
	}
}
