package main

import (
	"context"
	"embed"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"text/template"
)

//go:embed text/*.md
var texts embed.FS

var templates = template.Must(template.New("").ParseFS(texts, "text/*.md"))

// A letter is what the texts are filled with. All of it is ours, except for the titles of advisories,
// which clean has been over, and the names and versions of modules, which proper has checked.
type letter struct {
	plan
	result
	Repo    string // its address
	RunURL  string // of the tests
	LookURL string // of the run that looked
	Now     string // the version that the files name
	Rows    []row
	Engines []engineNews
	Changes []change
	Guess   bool // the update may not have the fix
	Stuck   bool // there's an advisory without an update
	Waiting bool // and one that only needs a release
	Hand    bool
	Publish string // GitHub's form for a release, filled in
}

type row struct{ ID, URL, Severity, Title, Kind string }

// An engineNews is an engine that has an advisory here. If it changes, there's an address with what's new.
type engineNews struct{ Name, Runs, Module, To, URL string }

type change struct{ Module, From, To string }

func (l letter) Names() string {
	return l.each(func(e engineNews) string { return e.Name + ", which runs the " + e.Runs + " in plugins" })
}
func (l letter) Languages() string { return l.each(func(e engineNews) string { return e.Runs }) }

func (l letter) each(word func(engineNews) string) string {
	var words []string
	for _, e := range l.Engines {
		words = append(words, word(e))
	}
	return strings.Join(words, " and ")
}

func (b *bench) text(ctx context.Context, name string, p plan, r result, about items) (string, error) {
	l := letter{
		plan: p, result: r, Repo: b.site + "/" + b.repo, RunURL: b.runURL(r.Run), LookURL: b.runURL(0),
		Guess: len(about.only(newest)) > 0, Waiting: len(about.only(release)) > 0, Hand: len(about.only(byHand)) > 0,
		Stuck: len(about.only(out, none, byHand)) > 0,
	}
	files, err := b.read("go.mod")
	if err != nil {
		return "", err
	}
	if l.Now, err = b.start(ctx, ".github/scripts/version.sh"); err != nil {
		return "", err
	}
	before, _ := split(files[0])
	after, _ := split(p.Mod)
	for _, module := range slices.Sorted(maps.Keys(merge(before, after))) {
		if before[module] != after[module] {
			l.Changes = append(l.Changes, change{module, before[module], after[module]})
		}
	}
	for _, e := range engines {
		all, err := b.advisories(ctx, e)
		if err != nil {
			return "", err
		}
		had := len(l.Rows)
		for _, a := range all {
			for _, it := range about {
				if it.id == a.id {
					l.Rows = append(l.Rows, row{a.id, "https://github.com/" + e.repo + "/security/advisories/" + a.id, a.severity, a.title, it.kind})
				}
			}
		}
		if len(l.Rows) > had {
			news := engineNews{Name: e.name(), Runs: e.runs, Module: e.module, To: after[e.module]}
			if from, to := ref(before[e.module]), ref(after[e.module]); from != to {
				news.URL = fmt.Sprintf("https://github.com/%s/compare/%s...%s", e.repo, from, to)
			}
			l.Engines = append(l.Engines, news)
		}
	}
	if len(l.Rows) != len(about) {
		return "", fmt.Errorf("the advisories have changed since this began, so it waits for the next time")
	}
	if fixed := about.only(named, newest, release); name != "notes" && len(fixed) > 0 {
		notes, err := b.text(ctx, "notes", p, r, fixed)
		if err != nil {
			return "", err
		}
		l.Publish = l.Repo + "/releases/new?" + url.Values{
			"tag": {"v" + p.Version}, "target": {p.Base}, "title": {"Firstline " + p.Version}, "body": {notes},
		}.Encode()
	}
	return l.fill(name), nil
}

func (l letter) fill(name string) string {
	var text strings.Builder
	if err := templates.ExecuteTemplate(&text, name+".md", l); err != nil {
		panic(err) // a mistake in a template, which the tests find
	}
	return text.String()
}

func merge(a, b map[string]string) map[string]string {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return all
}

// title is for the pull request and its commit, so it has nothing from an advisory but its ID.
func (b *bench) title(ctx context.Context, about items) (string, error) {
	var names []string
	for _, e := range engines {
		all, err := b.advisories(ctx, e)
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(all, func(a advisory) bool {
			return slices.ContainsFunc(about, func(it item) bool { return it.id == a.id })
		}) {
			names = append(names, e.name())
		}
	}
	what := about[0].id
	if len(about) > 1 {
		what = fmt.Sprintf("%d advisories", len(about))
	}
	return "fix(plugins): update " + strings.Join(names, " and ") + " for " + what, nil
}
