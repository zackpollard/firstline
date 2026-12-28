package tools

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// mostReads is how many requests to read something wait for a person at once in an incident.
const mostReads = 5

// judge compares a call with what its host's file lists. A runner that doesn't send its list
// refuses the rest by itself.
func (p *prepared) judge() {
	if p.runner == nil {
		return
	}
	list, revision, ok := runnerproto.Asking(p.runner.Tools)
	if !ok {
		return
	}
	p.limits = runnerproto.Judge(list, p.spec.Name, func(name string) string { text, _ := p.texts[name].(string); return text })
	if p.limits.Asks() {
		p.session = revision
	}
}

// asks reports whether a person can approve this tool for something that a host doesn't list.
func (t tool) asks() bool {
	_, builtin := runnerproto.Builtins[t.spec.Name]
	return builtin && !domain.IsCommand(t.spec.Name) && slices.ContainsFunc(t.runners, func(r domain.Runner) bool {
		_, _, ok := runnerproto.Asking(r.Tools)
		return ok
	})
}

// plain is what's safe to repeat in Firstline's own words. The model chose the name, and the owner
// of the host its patterns.
var plain = regexp.MustCompile(`^[A-Za-z0-9/*?\[][A-Za-z0-9 ._/@:*?\[\]'-]{0,119}$`)

// listable is an entry of a host's list that can't be read as a sentence.
var listable = regexp.MustCompile(`^[A-Za-z0-9/*?\[][A-Za-z0-9._/@:*?\[\]-]{0,119}$`)

func (p prepared) what() string {
	if plain.MatchString(p.limits.What) {
		return p.limits.What
	}
	return "This"
}

// unlisted says why somebody has to be asked although no rule asks.
func (p prepared) unlisted() string {
	switch {
	case p.limits.Verdict == runnerproto.SwitchedOff:
		return p.spec.Name + " isn't switched on for " + p.runnerName() + ", so a person has to approve each use."
	case p.spec.Class.Acts():
		return p.what() + " isn't on this host's list, so a person has to approve this."
	case p.spec.Name == "http_check" || p.spec.Name == "tcp_check":
		return p.what() + " isn't on this host's list, so a person has to approve checking it."
	}
	return p.what() + " isn't on this host's list, so a person has to approve reading it."
}

func (p prepared) ruledOut() string {
	if p.limits.Verdict == runnerproto.NoKernel {
		return "This host's file rules out the kernel's log, so nobody can approve it here."
	}
	return p.what() + " is read-only in this host's file, so nobody can approve this here."
}

// reasonMissing also says what's listed, because using that needs nobody.
func (p prepared) reasonMissing() error {
	why := "is required, because " + p.what() + " isn't on this host's list. Say why you need it."
	if p.limits.Verdict == runnerproto.SwitchedOff {
		why = "is required: say why this is the right thing to do now"
	}
	var listed []string
	for _, name := range p.limits.Lists {
		if listable.MatchString(name) && len(listed) < 20 {
			listed = append(listed, name)
		}
	}
	if len(listed) > 0 && p.limits.Verdict == runnerproto.Unlisted {
		why += " Listed there, and free to use: " + strings.Join(listed, ", ")
	}
	return domain.Invalid(extraName(p.own, argReason), "%s", why)
}

// sameList refuses a call that's bound to another connection or file than the runner has now. A call
// that isn't bound has to be on the list, which one of an earlier version may not be.
func (s *Service) sameList(ctx context.Context, call domain.ToolCall, runner domain.Runner) error {
	t, ok := runnerproto.Builtins[call.Tool]
	if !ok {
		return nil
	}
	want := ""
	if list, revision, asks := runnerproto.Asking(runner.Tools); asks {
		a, err := t.Arguments(call.Args)
		if err != nil {
			return refused("its arguments don't fit any more")
		}
		if runnerproto.Judge(list, call.Tool, a.String).Asks() {
			want = call.Bound(revision)
		}
	}
	bound, err := s.Store.CallServerVersion(ctx, call.ID)
	if err == nil && bound != want {
		return refused("the runner's connection or its host's list changed")
	}
	return err
}
