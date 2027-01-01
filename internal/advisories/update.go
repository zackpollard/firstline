package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

// What became of an advisory, for whoever has to do something about it.
const (
	named   = "named"   // the update has the fix that the advisory names
	newest  = "newest"  // the advisory names none, so the update is the newest commit, and somebody has to read it
	out     = "out"     // it names a version that isn't there
	none    = "none"    // it names none, and we have the newest commit
	byHand  = "hand"    // there's something newer, but this can't make an update of it
	release = "release" // main has the fix, and the last release doesn't
)

// An option is an update of one engine and what it does for each advisory. Without a target it changes nothing.
type option struct {
	target string
	about  items
}

// options lists the updates of one engine that there could be. Those that help against most come first,
// and of those the smallest. The last one is to change nothing. Whatever somebody has said no to doesn't
// count, but if an update has the fix for that too, it says so. rest is what no update helps against.
func (b *bench) options(ctx context.Context, e engine, ours, proposed string, missing []advisory, history posts) (list []option, rest items, err error) {
	var commits []struct{ SHA string }
	if err := b.hub.public(ctx, e.repo+"/commits?per_page=1", &commits); err != nil {
		return nil, nil, err
	}
	if len(commits) == 0 || !commit.MatchString(commits[0].SHA) {
		return nil, nil, fmt.Errorf("GitHub didn't say what the newest commit of %s is", e.repo)
	}
	head := commits[0].SHA
	ahead, err := b.newer(ctx, e, ours, head)
	if err != nil {
		return nil, nil, err
	}

	var sure, guess, said []advisory
	covered := func(a advisory) bool { return slices.Contains(history.pull.about, item{a.id, newest}) }
	refresh := !b.byClock
	for _, a := range missing {
		kind, err := b.kind(ctx, a, ours, ahead)
		if err != nil {
			return nil, nil, err
		}
		it := items{{a.id, kind}}
		switch {
		case len(it.news(history.refused)) == 0:
			b.say("Somebody has closed or merged something about this: %s", it)
			if kind == named {
				said = append(said, a)
			}
		case kind == named:
			sure = append(sure, a)
		case kind == newest:
			guess = append(guess, a)
			refresh = refresh || !covered(a)
		default:
			rest = append(rest, it...)
		}
	}
	if len(sure)+len(guess) == 0 {
		return []option{{}}, rest, nil
	}

	var targets []string
	for _, a := range sure {
		targets = append(targets, a.fixes...)
	}
	slices.SortFunc(targets, older)
	// A guess can stay while somebody reads it. A new advisory or a manual run needs a fresh look.
	switch {
	case len(guess) == 0:
		targets = append(targets, proposed, head)
	case refresh:
		targets = append([]string{head, proposed}, targets...)
	default:
		targets = append([]string{proposed, head}, targets...)
	}
	for _, target := range targets {
		if target == "" {
			continue
		}
		if newer, err := b.newer(ctx, e, ours, target); err != nil {
			return nil, nil, err
		} else if !newer {
			continue
		}
		o := option{target: target}
		helps := false
		for _, a := range sure {
			has, err := b.has(ctx, a, target)
			if err != nil {
				return nil, nil, err
			}
			o.about = append(o.about, item{a.id, either(has, named)})
			helps = helps || has
		}
		for _, a := range guess {
			newer := target == head || target == proposed && covered(a)
			o.about = append(o.about, item{a.id, either(newer, newest)})
			helps = helps || newer
		}
		for _, a := range said {
			if has, err := b.has(ctx, a, target); err != nil {
				return nil, nil, err
			} else if has {
				o.about = append(o.about, item{a.id, named})
			}
		}
		if helps {
			list = append(list, o)
		}
	}
	slices.SortStableFunc(list, func(x, y option) int {
		return cmp.Compare(len(x.about.only(byHand)), len(y.about.only(byHand)))
	})
	var nothing option
	for _, a := range slices.Concat(sure, guess) {
		nothing.about = append(nothing.about, item{a.id, byHand})
	}
	return append(list, nothing), rest, nil
}

// either is what becomes of an advisory if an update helps against it, or if it doesn't.
func either(helps bool, kind string) string {
	if helps {
		return kind
	}
	return byHand
}

// kind says whether there could be an update for an advisory.
func (b *bench) kind(ctx context.Context, a advisory, ours string, ahead bool) (string, error) {
	if !a.named() {
		if ahead {
			return newest, nil
		}
		return none, nil
	}
	for _, fix := range a.needed(ours) {
		err := b.hub.public(ctx, fmt.Sprintf("%s/compare/%s...%s?per_page=1", a.engine.repo, ours, fix), nil)
		if errors.Is(err, errNotThere) {
			return out, nil
		}
		if err != nil {
			return "", err
		}
	}
	return named, nil
}

// update changes go.mod and go.sum in the checkout, one engine after the other, so that one which can't
// be updated doesn't hold up the other. An update that's in the pull request could be made once. If that
// fails now, it's trouble, and no reason to close it.
func (b *bench) update(ctx context.Context, missing []advisory, proposed []byte, history posts) (items, error) {
	first, err := b.read("go.mod")
	if err != nil {
		return nil, err
	}
	ours, _ := split(first[0])
	theirs, _ := split(proposed)
	var became items
	for _, e := range engines {
		mine := slices.DeleteFunc(slices.Clone(missing), func(a advisory) bool { return a.engine != e })
		if len(mine) == 0 {
			continue
		}
		before := ref(theirs[e.module])
		options, rest, err := b.options(ctx, e, ref(ours[e.module]), before, mine, history)
		if err != nil {
			return nil, err
		}
		became = append(became, rest...)
		for _, o := range options {
			done := o.target == ""
			if !done {
				if done, err = b.takes(ctx, e, o, first[0]); err != nil {
					return nil, err
				}
			}
			if done {
				became = append(became, o.about...)
				break
			}
			if o.target == before {
				return nil, errors.New("the update in the pull request can't be made again with go")
			}
		}
	}
	return became, nil
}

// takes has Go update an engine, and says whether it did. If not, both files are as they were.
func (b *bench) takes(ctx context.Context, e engine, o option, first []byte) (bool, error) {
	b.say("%s goes to %s", e.module, o.target)
	before, err := b.read("go.mod", "go.sum")
	if err != nil {
		return false, err
	}
	for _, args := range [][]string{{"get", e.module + "@" + o.target}, {"mod", "tidy"}} {
		if ok, err := b.goes(ctx, e, args...); err != nil {
			return false, err
		} else if !ok {
			return false, b.write(before)
		}
	}
	after, err := b.read("go.mod", "go.sum")
	if err != nil {
		return false, err
	}
	if err := proper(first, after[0], after[1]); err != nil {
		b.say("%s", err)
		return false, b.write(before)
	}
	// Go picks the version itself, so look at what it has picked.
	if lacks, err := b.lacks(ctx, after[0], o.about); err != nil {
		return false, err
	} else if lacks != "" {
		b.say("What Go made of it doesn't have the fix for %s", lacks)
		return false, b.write(before)
	}
	return true, nil
}

// lacks names an advisory that a go.mod doesn't have the fix for, although it's said to.
func (b *bench) lacks(ctx context.Context, mod []byte, about items) (string, error) {
	missing, err := b.missing(ctx, mod)
	for _, a := range missing {
		if slices.Contains(about, item{a.id, named}) {
			return a.id, nil
		}
	}
	return "", err
}

// goes runs Go, and says whether that worked. It's patient, because Go doesn't ask twice for a file that
// it didn't get. When it still fails, that can be a no for good: this Go is too old, or a version isn't
// one for Go, though GitHub has it. But if Go doesn't even get the list of versions, there's trouble on
// the way, and tomorrow is another day.
func (b *bench) goes(ctx context.Context, e engine, args ...string) (ok bool, err error) {
	patiently(ctx, b.hub.wait, func() bool {
		_, err := b.start(ctx, "go", args...)
		ok = err == nil
		return ok
	})
	if !ok {
		_, err = b.start(ctx, "go", "list", "-m", "-versions", e.module)
	}
	return ok, err
}

func (b *bench) read(names ...string) ([][]byte, error) {
	var list [][]byte
	for _, name := range names {
		text, err := os.ReadFile(filepath.Join(b.dir, name))
		if err != nil {
			return nil, err
		}
		list = append(list, text)
	}
	return list, nil
}

// write puts back what read has read of go.mod and go.sum.
func (b *bench) write(files [][]byte) error {
	return errors.Join(
		os.WriteFile(filepath.Join(b.dir, "go.mod"), files[0], 0o644), //nolint:gosec // everybody may read it
		os.WriteFile(filepath.Join(b.dir, "go.sum"), files[1], 0o644), //nolint:gosec // as above
	)
}

func (b *bench) git(ctx context.Context, args ...string) (string, error) {
	return b.start(ctx, "git", args...)
}

// start returns what a command prints. What it complains about goes into the log, where GitHub takes
// lines that begin with :: for commands. A stranger's words can be in there, so it doesn't meanwhile.
func (b *bench) start(ctx context.Context, name string, args ...string) (string, error) {
	var answer, trouble bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // every argument is ours or has been checked
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = b.dir, b.env, &answer, &trouble
	err := cmd.Run()
	if trouble.Len() > 0 {
		end := rand.Text()
		b.say("::stop-commands::%s\n%s\n::%s::", end, bytes.TrimSpace(trouble.Bytes()), end)
	}
	if err != nil {
		return "", fmt.Errorf("%s %s failed", filepath.Base(name), args[0])
	}
	return string(bytes.TrimSpace(answer.Bytes())), nil
}
