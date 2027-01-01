package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// An engine is what runs plugins. The module is go.mod's name for it, and the repository is where it is today.
type engine struct{ module, repo, runs string }

func (e engine) name() string { return path.Base(e.repo) }

var engines = []engine{
	{"github.com/dop251/goja", "dop251/goja", "JavaScript"},
	{"github.com/tetratelabs/wazero", "wazero/wazero", "WebAssembly"},
}

// seen are advisories that somebody has looked at and that need no fix here, and why.
var seen = map[string]string{}

// An advisory is what's left of one after reading: nothing in it can do any harm.
type advisory struct {
	engine              engine
	id, severity, title string
	// Which commits and tags have the fix. An empty one stands for something that the advisory names
	// none for, or none that anybody can read.
	fixes []string
}

func (a advisory) named() bool { return !slices.Contains(a.fixes, "") }

var (
	advisoryID = regexp.MustCompile(`^GHSA(-[0-9a-z]{4}){3}$`)
	// What a title may have. Without the rest it can't mention people, link, close an issue or leave its quotes.
	unwanted = regexp.MustCompile(`[^A-Za-z0-9 .,;()_+=*-]+`)
	// GH-12 is an issue too.
	issueLink = regexp.MustCompile(`(?i)\bgh-`)
	between   = regexp.MustCompile(`[,;\s]+`)
)

func clean(title string) string {
	title = issueLink.ReplaceAllString(unwanted.ReplaceAllString(title, " "), "gh ")
	title = strings.Join(strings.Fields(title), " ")
	return strings.TrimSpace(title[:min(len(title), 120)])
}

// advisories reads what a project has published, once.
func (b *bench) advisories(ctx context.Context, e engine) ([]advisory, error) {
	if list, ok := b.known[e.repo]; ok {
		return list, nil
	}
	var answer []struct {
		ID              string  `json:"ghsa_id"`
		Severity        string  `json:"severity"`
		Summary         string  `json:"summary"`
		Withdrawn       *string `json:"withdrawn_at"`
		Vulnerabilities []struct {
			Patched string `json:"patched_versions"`
		} `json:"vulnerabilities"`
	}
	if err := b.hub.public(ctx, e.repo+"/security-advisories?state=published&per_page=100", &answer); err != nil {
		return nil, err
	}
	// Null isn't an empty list, and a full page may not be all of them.
	if answer == nil || len(answer) == 100 {
		return nil, fmt.Errorf("GitHub didn't say which advisories %s has", e.repo)
	}
	list := []advisory{}
	for _, it := range answer {
		if it.Withdrawn != nil {
			continue
		}
		if !advisoryID.MatchString(it.ID) {
			return nil, fmt.Errorf("%s has an advisory without a proper ID", e.repo)
		}
		a := advisory{engine: e, id: it.ID, severity: "not said", title: clean(it.Summary)}
		if slices.Contains([]string{"critical", "high", "medium", "low"}, it.Severity) {
			a.severity = it.Severity
		}
		for _, v := range it.Vulnerabilities {
			named := false
			for _, word := range between.Split(v.Patched, -1) {
				if word = strings.TrimPrefix(word, ">="); word != "" {
					a.fixes = append(a.fixes, ref(word))
					named = true
				}
			}
			if !named {
				a.fixes = append(a.fixes, "")
			}
		}
		if len(a.fixes) == 0 {
			a.fixes = []string{""}
		}
		list = append(list, a)
	}
	b.known[e.repo] = list
	return list, nil
}

// numbers takes a tag apart. Anything else has none.
func numbers(ref string) []int {
	if !strings.HasPrefix(ref, "v") {
		return nil
	}
	var list []int
	for part := range strings.SplitSeq(ref[1:], ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		list = append(list, n)
	}
	return list
}

func older(a, b string) int {
	return cmp.Or(slices.Compare(numbers(a), numbers(b)), strings.Compare(a, b))
}

// needed says which fixes a version has to have: all commits that the advisory names. A project that
// looks after several lines of releases names a tag of each. Then it's the one of the same line, or the newest.
func (a advisory) needed(ours string) []string {
	if slices.ContainsFunc(a.fixes, func(f string) bool { return numbers(f) == nil }) {
		return a.fixes
	}
	line := func(ref string) []int { n := numbers(ref); return n[:min(2, len(n))] }
	best := slices.MaxFunc(a.fixes, older)
	var same []string
	for _, f := range a.fixes {
		if slices.Equal(line(f), line(ours)) {
			same = append(same, f)
		}
	}
	if len(same) > 0 {
		best = slices.MaxFunc(same, older)
	}
	return []string{best}
}

// contains says whether one commit or tag of a project came after another. It didn't if one of them isn't there.
func (b *bench) contains(ctx context.Context, e engine, ours, other string) (bool, error) {
	var answer struct {
		Behind *int `json:"behind_by"`
	}
	err := b.hub.public(ctx, fmt.Sprintf("%s/compare/%s...%s?per_page=1", e.repo, other, ours), &answer)
	switch {
	case errors.Is(err, errNotThere):
		return false, nil
	case err != nil:
		return false, err
	case answer.Behind == nil:
		return false, fmt.Errorf("GitHub didn't say whether %s of %s came after %s", ours, e.repo, other)
	}
	return *answer.Behind == 0, nil
}

// newer says whether going from one to the other is an update.
func (b *bench) newer(ctx context.Context, e engine, ours, other string) (bool, error) {
	if numbers(ours) != nil && numbers(other) != nil {
		return older(ours, other) < 0, nil
	}
	if strings.HasPrefix(other, ours) || strings.HasPrefix(ours, other) {
		return false, nil // the same commit, once in short
	}
	return b.contains(ctx, e, other, ours)
}

// has says whether a version has the fix. If nobody can read which one it is, it hasn't.
func (b *bench) has(ctx context.Context, a advisory, ours string) (bool, error) {
	for _, fix := range a.needed(ours) {
		if fix == "" {
			return false, nil
		}
		if ok, err := b.contains(ctx, a.engine, ours, fix); !ok {
			return false, err
		}
	}
	return true, nil
}

// missing says which advisories a go.mod might not have the fix for. One without an engine has no plugins.
func (b *bench) missing(ctx context.Context, mod []byte) ([]advisory, error) {
	versions, _ := split(mod)
	var list []advisory
	for _, e := range engines {
		version, ok := versions[e.module]
		if !ok {
			continue
		}
		if ref(version) == "" {
			return nil, fmt.Errorf("nobody can read the version of %s in go.mod", e.module)
		}
		all, err := b.advisories(ctx, e)
		if err != nil {
			return nil, err
		}
		for _, a := range all {
			if seen[a.id] != "" {
				continue
			}
			ok, err := b.has(ctx, a, ref(version))
			if err != nil {
				return nil, err
			}
			if !ok {
				list = append(list, a)
			}
		}
	}
	return list, nil
}

// installed fails if an engine isn't in go.mod, because then nobody would hear of its advisories.
func installed(mod []byte) error {
	versions, _ := split(mod)
	for _, e := range engines {
		if versions[e.module] == "" {
			return fmt.Errorf("go.mod doesn't have %s. If the engine has another name now, write that into internal/advisories/engines.go", e.module)
		}
	}
	return nil
}

func (b *bench) check(ctx context.Context, mod []byte) error {
	if err := installed(mod); err != nil {
		return err
	}
	list, err := b.missing(ctx, mod)
	if err != nil {
		return err
	}
	for _, a := range list {
		b.say("%s might not have the fix for https://github.com/%s/security/advisories/%s", a.engine.name(), a.engine.repo, a.id)
	}
	if len(list) > 0 {
		return errors.New("update it, or write into internal/advisories/engines.go why it needs no fix")
	}
	b.say("Both engines have the fixes of all advisories")
	return nil
}
