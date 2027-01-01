package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	branch = "fix/plugin-engines"
	bot    = "github-actions[bot]"
	mail   = "41898282+github-actions[bot]@users.noreply.github.com"
)

// A plan is what look hands over. It names advisories, and has nothing that they say.
type plan struct {
	Base string `json:"base"` // main

	Pull        items `json:"pull"` // what a pull request has to be about. Empty if there's nothing to do with one
	PullNumber  int   `json:"pull_number"`
	Try         bool  `json:"try"` // it needs a new commit, or new tests
	Issue       items `json:"issue"`
	IssueNumber int   `json:"issue_number"`
	Over        []int `json:"over"` // to be closed

	Was    string `json:"was"`    // where the branch is now, or nothing
	Theirs bool   `json:"theirs"` // it has commits of somebody else, and no open pull request
	Passed bool   `json:"passed"` // all tests passed there, before there was more

	Release string `json:"release"` // the last one
	Version string `json:"version"` // the one that goes out with the update
	// The next job gets all this in one variable, which can have 128 kB. go.sum has 37 now.
	Mod []byte `json:"mod"`
	Sum []byte `json:"sum"`
}

func (p plan) tells() bool { return len(p.Pull)+len(p.Issue)+len(p.Over) > 0 }

func (b *bench) look(ctx context.Context) (p plan, err error) {
	var repo struct {
		Base string `json:"default_branch"`
	}
	if err := b.hub.get(ctx, b.repo, &repo); err != nil {
		return p, err
	}
	if p.Base = repo.Base; b.ref != p.Base {
		return p, errors.New("this only works on the default branch")
	}
	if dirty, err := b.git(ctx, "status", "--porcelain"); err != nil || dirty != "" {
		return p, errors.New("the checkout has changes")
	}
	files, err := b.read("go.mod")
	if err != nil {
		return p, err
	}
	if err := installed(files[0]); err != nil {
		return p, err
	}
	missing, err := b.missing(ctx, files[0])
	if err != nil {
		return p, err
	}
	said, err := b.said(ctx)
	if err != nil {
		return p, err
	}
	waiting, err := b.unreleased(ctx, &p, missing, said)
	if err != nil {
		return p, err
	}

	var proposed string
	if said.pull.number != 0 {
		proposed, _ = b.git(ctx, "show", "refs/remotes/origin/"+branch+":go.mod") // gone is as good as none
	}
	defer func() {
		if _, reset := b.git(ctx, "reset", "--hard", "--quiet"); err == nil {
			err = reset
		}
	}()
	became, err := b.update(ctx, missing, []byte(proposed), said)
	if err != nil {
		return p, err
	}
	if err := b.next(ctx, &p); err != nil {
		return p, err
	}
	if files, err = b.read("go.mod", "go.sum"); err != nil {
		return p, err
	}
	p.Mod, p.Sum = files[0], files[1]

	if err := b.planPull(ctx, &p, became.only(named, newest), said.pull); err != nil {
		return p, err
	}
	issue := append(became.only(out, none, byHand), waiting...).news(said.refused)
	switch open := said.issue; {
	case len(issue) == 0 && open.number != 0:
		p.Over = append(p.Over, open.number)
	case issue.String() != open.about.String():
		p.Issue, p.IssueNumber = issue, open.number
	}
	b.say("Pull request: %s. Issue: %s. Over: %v", p.Pull, p.Issue, p.Over)
	return p, nil
}

// planPull decides whether the pull request has to be opened, changed or closed.
func (b *bench) planPull(ctx context.Context, p *plan, pull items, open post) error {
	if len(pull) == 0 {
		if open.number != 0 {
			p.Over = append(p.Over, open.number)
		}
		return nil
	}
	tip, _ := b.git(ctx, "rev-parse", "--quiet", "--verify", "refs/remotes/origin/"+branch) // or there's none yet
	theirs, err := b.others(ctx, tip)
	if err != nil {
		return err
	}
	if open.number == 0 {
		p.Pull, p.Try, p.Was, p.Theirs = pull, true, tip, theirs
		return nil
	}
	same, err := b.unchanged(ctx, p.Version)
	if err != nil {
		return err
	}
	changed := pull.String() != open.about.String()
	tested := tip == open.commit
	switch {
	case theirs:
		b.say("The branch has commits of somebody else, so it stays as it is")
	case changed, !same, !tested, open.tests == "unknown":
		p.Try = true
	case open.tests == "failed":
		p.Try = !b.byClock // they can fail by chance, so a person can have them run again
	}
	if !p.Try && !changed {
		return nil
	}
	p.Pull, p.PullNumber = pull, open.number
	if p.Try {
		p.Was = tip
		p.Passed = tested && open.tests == "passed" && len(pull.news(open.about)) > 0
	}
	return nil
}

// unchanged says whether merging the branch would still do what the checkout has now.
func (b *bench) unchanged(ctx context.Context, version string) (bool, error) {
	if err := b.number(ctx, version); err != nil {
		return false, err
	}
	if _, err := b.git(ctx, "add", "--update"); err != nil {
		return false, err
	}
	want, err := b.git(ctx, "write-tree")
	if err != nil {
		return false, err
	}
	merged, err := b.git(ctx, "merge-tree", "--write-tree", "HEAD", "refs/remotes/origin/"+branch)
	return err == nil && merged == want, nil // it fails if they don't fit together
}

// others says whether the branch has a commit that somebody else has made. Whoever amends
// or rebases one of ours is its committer, and we stay its author.
func (b *bench) others(ctx context.Context, tip string) (bool, error) {
	if tip == "" {
		return false, nil
	}
	people, err := b.git(ctx, "log", "--format=%ae%n%ce", "HEAD.."+tip)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(strings.Fields(people), func(address string) bool { return address != mail }), nil
}

// unreleased looks at what people run, which is the last release and not main.
func (b *bench) unreleased(ctx context.Context, p *plan, missing []advisory, said posts) (items, error) {
	var last struct {
		Tag string `json:"tag_name"`
	}
	err := b.hub.get(ctx, b.repo+"/releases/latest", &last)
	if errors.Is(err, errNotThere) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !releaseTag.MatchString(last.Tag) {
		return nil, errors.New("the last release has no version like v1.2.3")
	}
	p.Release = last.Tag[1:]
	mod, err := b.git(ctx, "show", "refs/tags/"+last.Tag+":go.mod")
	if err != nil {
		return nil, err
	}
	there, err := b.missing(ctx, []byte(mod))
	if err != nil {
		return nil, err
	}
	versions, _ := split([]byte(mod))
	var list items
	for _, a := range there {
		waits := !slices.ContainsFunc(missing, func(m advisory) bool { return m.id == a.id })
		if number := said.merged[a.id]; !waits && number != 0 {
			if waits, err = b.behind(ctx, a.engine, versions[a.engine.module], number); err != nil {
				return nil, err
			}
		}
		if waits {
			list = append(list, item{a.id, release})
		}
	}
	return list, nil
}

// behind says whether a version is older than the one that a merged pull request brought. Nothing says
// whether a guess has the fix, but whoever merged it has read it.
func (b *bench) behind(ctx context.Context, e engine, version string, number int) (bool, error) {
	// GitHub keeps a pull request's commits, also without its branch. It doesn't say which one it became on main.
	var mod struct{ Content []byte }
	if err := b.hub.get(ctx, fmt.Sprintf("%s/contents/go.mod?ref=refs/pull/%d/head", b.repo, number), &mod); err != nil {
		return false, err
	}
	merged, _ := split(mod.Content)
	return b.newer(ctx, e, ref(version), ref(merged[e.module]))
}

var releaseTag = regexp.MustCompile(`^v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$`)

// next is the version that goes out with the update. The files name the last release until somebody
// writes the next one into them.
func (b *bench) next(ctx context.Context, p *plan) error {
	version, err := b.start(ctx, filepath.Join(".github", "scripts", "version.sh"))
	if err != nil {
		return err
	}
	n := numbers("v" + version)
	if len(n) != 3 {
		return errors.New("nobody can read which version the files name")
	}
	// A release can come from another branch, and then main doesn't know its number.
	if last := numbers("v" + p.Release); slices.Compare(n, last) < 0 {
		n = last
	}
	for ; ; n[2]++ {
		p.Version = fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2])
		if tagged, err := b.git(ctx, "tag", "--list", "v"+p.Version); err != nil || tagged == "" {
			return err
		}
	}
}

// number writes a version into every file that names one.
func (b *bench) number(ctx context.Context, version string) error {
	_, err := b.start(ctx, filepath.Join(".github", "scripts", "version.sh"), version)
	return err
}
