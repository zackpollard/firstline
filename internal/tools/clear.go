package tools

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// Some sources never say that an alarm is over, because the alarm is gone. Then the responder can clear
// the check. What it read may have tricked it into that, so everything here holds whatever it believes.

const clearCheck = "clear_check"

// quietFor is how long a source has to be silent about a check before it can be cleared. It gives a source
// that repeats itself the time to do so, and an alarm that comes and goes the time to come back.
const quietFor = 5 * time.Minute

// clearsChecks leaves this to the responder, and shows it where its tools are listed. A person can mark
// a check as incorrect, and nothing here knows what a connected agent has looked at.
func clearsChecks(c core.ToolCaller) bool {
	return c.Actor.Kind == domain.ActorAgent || c.Actor.Kind == domain.ActorSystem
}

// onDay has the day too, because an incident can go on for more than one.
func onDay(t time.Time) string { return t.UTC().Format("2 Jan 15:04:05 UTC") }

type clearArgs struct {
	Check    string `json:"check"`
	Evidence string `json:"evidence"`
}

func (s *Service) clearCheck(ctx context.Context, c platformCall, a clearArgs) (answer, error) {
	// A check that joined while holdOpen waited for the incident isn't held yet, and an alert about it
	// could come between the limits and the change.
	if _, err := s.Store.IncidentChecksForChange(ctx, c.incident.ID, nil); err != nil {
		return answer{}, err
	}
	if err := s.mayClear(ctx, *c.incident, a.Check, c.call.RequestedAt); err != nil {
		return answer{}, err
	}
	i, err := s.Incidents.ForgetCheck(ctx, c.call.Actor, c.incident.ID, a.Check, plainText(a.Evidence))
	if err != nil {
		return answer{}, err
	}
	next := ""
	switch {
	case i.StableSince == nil:
	case i.OwnerKind == domain.OwnerUser:
		next = " No check counts now. A person leads this incident, so it stays open until they end it."
	case i.HoldResolve:
		next = " No check counts now, but the incident is held open."
	case i.HasManualImpact():
		next = " No check counts now, but an impact that was set by hand keeps the incident open. Once nothing is affected any more, clear that with set_component_status."
	default:
		next = " No check counts now, so the incident resolves by itself soon, unless one fires again or something still waits for a person."
	}
	return confirm("The check is cleared. It's unknown until its source reports it again, and then it counts again.%s", next)
}

// askToClear refuses before anybody is asked about a call that would be refused after their yes. Things
// can change until then, so clearCheck looks again. Whoever is asked hears which check it's about,
// because its ID says nothing to them.
func (s *Service) askToClear(ctx context.Context, incident domain.Incident, args json.RawMessage) (about string, err error) {
	var a clearArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	if err := s.mayClear(ctx, incident, a.Check, s.Clock.Now()); err != nil {
		return "", err
	}
	c, err := s.Store.Check(ctx, a.Check)
	return "It's about the check “" + visible(short(c.Name, 200)) + "”.", err
}

// mayClear says why a check can't be cleared by a call that was made at a time. The answers hold only
// Firstline's own words, because they reach the model as such.
func (s *Service) mayClear(ctx context.Context, incident domain.Incident, checkID string, asked time.Time) error {
	c, err := s.Store.Check(ctx, checkID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && deref(c.IncidentID) != incident.ID {
		return domain.Invalid("check", "there is no check with that ID on this incident; get_checks shows them all")
	}
	if err != nil {
		return err
	}
	cleared, err := s.Store.ResponderCleared(ctx, incident.ID, c.ID)
	if err != nil {
		return err
	}
	switch {
	case c.State == domain.CheckOK:
		return domain.Invalid("", "This check has recovered already. Its source said so at %s, so there's nothing to clear.", onDay(c.StateSince))
	case !c.Counts() && cleared != nil:
		return domain.Invalid("", "You cleared this check already, at %s.", onDay(*cleared))
	case !c.Counts():
		return domain.Invalid("", "This check doesn't count now, so there's nothing to clear.")
	case c.SourceID == domain.BuiltinSourceID:
		return domain.Invalid("", "Firstline looks at this one itself, so it clears by itself once all is well. If the check is wrong, ask a person.")
	}
	reported, err := s.Store.LastFiring(ctx, c)
	if err != nil {
		return err
	}
	at := onDay(reported)
	if cleared != nil {
		return domain.Invalid("", "You cleared this check at %s, and its source reported it again at %s. So the alarm is still there, and you can't clear it again in this incident. A person can still mark it as incorrect.", onDay(*cleared), at)
	}
	if reported.After(asked) {
		return domain.Invalid("", "Its source reported it again at %s, after you asked for this. See what the source says now.", at)
	}
	if from := reported.Add(quietFor); s.Clock.Now().Before(from) {
		return domain.Invalid("", "Its source still reported it at %s. If it has said nothing more by %s, look at the source again and clear the check then. schedule_followup can wake you.", at, onDay(from))
	}
	looked, err := s.Store.ResponderLooked(ctx, incident.ID, reported, asked, s.OwnPages...)
	if err != nil {
		return err
	}
	if !looked {
		return domain.Invalid("", "You haven't looked at anything outside Firstline since its source reported it at %s. See first what the source says now, with a tool that reads, a command, a request or a web page.", at)
	}
	return nil
}

// stillFiring tells the responder about clearCheck when it can't resolve an incident because of a check
// that may never hear from its source again. The incident service refuses as well, but its words count
// as data, and this mustn't sound like something that an alert could say.
func (s *Service) stillFiring(ctx context.Context, c platformCall) error {
	if c.call.Actor.Kind != domain.ActorAgent {
		return nil
	}
	checks, err := s.Store.Checks(ctx, store.CheckFilter{IncidentID: c.incident.ID})
	if err != nil {
		return err
	}
	var firing []string
	reported := false
	for _, k := range checks {
		if k.Counts() {
			firing = append(firing, "- "+visible(short(k.Name, 200)))
			reported = reported || k.SourceID != domain.BuiltinSourceID
		}
	}
	if !reported {
		return nil
	}
	return domain.Invalid("", "It can't be resolved while checks are firing:\n%s\nIf the source of one can't say itself that it's over, because the alarm, its container or its monitor is gone or the source restarted, look at the source and use clear_check. That the service works isn't enough.",
		checkLines(firing))
}
