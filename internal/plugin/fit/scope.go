package fit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/redact"
)

// session is one provider with its settings, for as long as somebody uses it. It does one call at a time.
type session struct {
	plugin   *Plugin
	provider file.Provider
	rt       integration.Runtime
	settings map[string]string
	key      stateKey
	// hidden is what the code isn't given, and secrets is what nobody should read in its texts.
	hidden, secrets []string
	open            *run.Session // nil before the first call
}

// session begins with settings that passed the Check of Info, with the defaults filled in. It calls nobody.
func (p *Plugin) session(v file.Provider, rt integration.Runtime, settings map[string]string) (*session, error) {
	settings, err := v.Settle(settings)
	if err != nil {
		return nil, err
	}
	s := &session{plugin: p, provider: v, rt: rt, settings: settings, key: keyOf(v.Kind, settings)}
	for _, f := range v.Fields {
		if value := settings[f.Name]; f.Type == "secret" && value != "" {
			s.secret(value)
			if !f.Read {
				s.hidden = append(s.hidden, value)
			}
		}
	}
	return s, nil
}

// secret adds a value that nobody should read in what the code says. A very short one would be found in
// everything, and one that's longer than all that the code can say in nothing.
func (s *session) secret(value string) {
	if n := len(strings.TrimSpace(value)); n >= 4 && n <= api.LogSize {
		s.secrets = append(s.secrets, value)
	}
}

func (s *session) hide(text string) string {
	if text == "" {
		return ""
	}
	if write := s.plugin.options.AuthorText; write != nil {
		return write(text, s.secrets...)
	}
	return redact.StoredText(redact.Spellings(s.secrets...).Mask(text))
}

// tells says whether a text has a secret in it.
func (s *session) tells(text string) bool {
	return text != "" && redact.Spellings(s.secrets...).Mask(text) != text
}

// Close frees what the session has in the code's process.
func (s *session) Close() error {
	if s.open != nil {
		s.open.Close()
		s.open = nil
	}
	return nil
}

// opening is what the code finds out about itself.
func (s *session) opening(state json.RawMessage) api.Opening {
	o := api.Opening{Family: s.provider.Family, Kind: s.provider.Kind, Settings: map[string]any{}, State: state, Now: s.plugin.options.Now}
	for _, v := range s.plugin.file.Provides {
		o.Kinds = append(o.Kinds, v.Kind)
	}
	for _, f := range s.provider.Fields {
		if f.Type == "secret" && !f.Read {
			o.Unread = append(o.Unread, f.Name)
			continue
		}
		o.Settings[f.Name] = typed(f.Type, s.settings[f.Name])
	}
	return o
}

// typed is a setting the way that the code gets it. Info.Check has seen that it is one of that type.
func typed(kind, value string) any {
	if value == "" {
		return nil
	}
	switch kind {
	case "boolean":
		return value == "true"
	case "number":
		if n, err := strconv.ParseFloat(value, 64); err == nil {
			return n
		}
	}
	return value
}

// scope is what one run may ask for.
func (s *session) scope() *run.Scope {
	out := &run.Scope{Entered: s.rt.Transport(), Settings: s.settings, Hidden: s.hidden}
	if hosts := s.plugin.options.Hosts; hosts != nil {
		out.Written = hosts(s.rt)
	}
	for _, r := range s.provider.Network {
		out.Network = append(out.Network, run.Reach{Host: r.Host, Setting: r.Setting, Headers: r.Headers, Basic: r.Basic})
	}
	return out
}

// do runs a function, and gives read what it returned and what Firstline saw of it. If read says that the answer
// is wrong, that's a mistake in the code.
//
// If it fails and the last answer was a no to the login, what the code kept from earlier calls is dropped. If there
// was something, the function runs once more without it, unless it had changed something by then. So read can
// be called twice.
func (s *session) do(ctx context.Context, c run.Call, read func(api.Raw, run.Report) error) error {
	family := api.FamilyOf(s.provider.Family)
	ctx, cancel := context.WithTimeout(ctx, family.Time)
	defer cancel()
	// Both runs share the code's part of the time. See run.Call.
	now := time.Now()
	end, _ := ctx.Deadline()
	c.Until = now.Add(time.Duration(float64(end.Sub(now)) * float64(family.Code) / float64(family.Time)))

	states := &s.plugin.states
	if s.open == nil {
		s.open = s.plugin.code.Open(s.opening(states.get(s.key, s.rt.Now())))
	}
	for {
		had := s.open.State()
		did, err := s.once(ctx, c, read)
		if err == nil {
			states.keep(s.key, s.open.State(), s.rt.Now())
			return nil
		}
		refused := did.Last == http.StatusUnauthorized || did.Last == http.StatusForbidden
		if refused || nothing(s.open.State()) {
			states.drop(s.key, had)
		}
		if !refused {
			return s.plugin.words(err)
		}
		s.open.Close()
		s.open = s.plugin.code.Open(s.opening(nil)) // so there's no third try
		if nothing(had) || did.Changed != "" || did.Page != run.Unasked || ctx.Err() != nil || !time.Now().Before(c.Until) {
			return s.plugin.words(err)
		}
	}
}

// once is one run of a function. Nothing secret is left in its error.
func (s *session) once(ctx context.Context, c run.Call, read func(api.Raw, run.Report) error) (run.Report, error) {
	c.Scope = s.scope()
	out, err := s.open.Do(ctx, c)
	did := c.Scope.Report()
	if err == nil {
		err = read(out, did)
	}
	ran := Ran{Kind: s.plugin.file.ID + "." + s.provider.Kind, Function: c.Fn, Said: s.hide(s.open.Said()), Told: s.tells(s.open.Said()), Report: did}
	if problem, ok := errors.AsType[*api.Problem](err); ok {
		ran.Told = ran.Told || s.tells(problem.Text) || s.tells(problem.Field)
		hidden := *problem
		hidden.Text = s.hide(problem.Text)
		err = &hidden
		// The code's process decides what's in here, so this looks whether there's such a setting.
		if _, known := s.provider.Field(problem.Field); problem.Kind == "invalid" && !known {
			err = &api.Crash{Text: fmt.Sprintf("problem: the plugin's file has no field called %q", s.hide(problem.Field))}
		} else if api.FamilyOf(s.provider.Family).Secret(c.Fn) && did.Last/100 == 2 && s.plugin.options.AuthorText == nil {
			// The code had an answer with a secret in it, which nobody can mask in what it says. An incident would show it.
			ran.Said = strings.TrimSpace(hidden.Text + "\n" + ran.Said)
			err = &api.Problem{Text: "it got an answer and didn't give the secret. Its page says more"}
		}
	}
	if crash, ok := errors.AsType[*api.Crash](err); ok {
		ran.Told = ran.Told || s.tells(crash.Text)
		err = &api.Crash{Text: s.hide(crash.Text)}
		ran.Crash = s.hide(crash.Text)
	} else if errors.Is(err, run.ErrGone) {
		ran.Crash = run.ErrGone.Error()
	}
	if tell := s.plugin.options.Ran; tell != nil && !errors.Is(err, run.ErrClosed) && !errors.Is(err, run.ErrUnlocked) {
		tell(ran)
	}
	return did, err
}

// said is an error in words for people, with what it was.
type said struct {
	text string
	error
}

func (s said) Error() string { return s.text }
func (s said) Unwrap() error { return s.error }

// words says what went wrong. It begins with the plugin's name, so that nobody takes its text for Firstline's.
func (p *Plugin) words(err error) error {
	name := p.file.Name
	if problem, ok := errors.AsType[*api.Problem](err); ok {
		text := oneLine(problem.Text)
		if text == "" {
			text = "it reported a problem and didn't say which"
		}
		text = name + ": " + text
		if problem.Kind == "invalid" {
			err = errors.Join(domain.Invalid(problem.Field, "%s", text), problem)
		}
		return said{text, err}
	}
	if _, ok := errors.AsType[*api.Crash](err); ok {
		return said{name + " has a mistake in it. Its page says more", err}
	}
	switch {
	case errors.Is(err, run.ErrGone):
		return said{name + " stopped before it was done. Its page says more", err}
	case errors.Is(err, run.ErrClosed):
		return said{name + " was updated or switched off just now. Try again", err}
	case errors.Is(err, run.ErrUnlocked):
		return said{name + " doesn't run, because this computer can't lock a plugin's process. Its page says more", err}
	case errors.Is(err, context.DeadlineExceeded):
		return said{name + " took too long", err}
	}
	return fmt.Errorf("%s: %w", name, err)
}

// longestText is how much of a plugin's text people see at once.
const longestText = 300

// oneLine is a text from outside for the middle of a sentence.
func oneLine(text string) string {
	text = domain.Visible(strings.Join(strings.Fields(text), " "))
	if r := []rune(text); len(r) > longestText {
		text = string(r[:longestText-1]) + "…"
	}
	return text
}
