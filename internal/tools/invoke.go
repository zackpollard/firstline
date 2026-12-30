package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/policy"
)

// Invoke checks a call, asks policy, records it, and runs it if it's allowed. Calls that
// couldn't be understood return an error and leave no trace, because there is nothing
// valid to record; everything else is recorded whatever the answer. An error always means
// that nothing ran.
func (s *Service) Invoke(ctx context.Context, caller core.ToolCaller, name string, raw json.RawMessage) (core.ToolOutcome, error) {
	switch caller.Actor.Kind {
	case domain.ActorAgent, domain.ActorToken, domain.ActorUser:
	default:
		return core.ToolOutcome{}, domain.ErrForbidden
	}
	p, err := s.prepare(ctx, caller, name, raw)
	if err != nil {
		return core.ToolOutcome{}, err
	}
	if p.spec.Class.Acts() && p.reason == "" {
		return core.ToolOutcome{}, domain.Invalid(extraName(p.own, argReason), "is required: say why this is the right thing to do now")
	}
	if p.limits.Asks() && p.reason == "" {
		return core.ToolOutcome{}, p.reasonMissing()
	}
	if p.tool.needsIncident() && p.incidentID == "" {
		return core.ToolOutcome{}, domain.Invalid(extraName(p.own, argIncident), "is required")
	}
	if name == propose {
		if p.incidentID == "" {
			return core.ToolOutcome{}, domain.Invalid("incident", "name an open incident")
		}
		if err := s.prepareChange(ctx, caller, &p); err != nil {
			return core.ToolOutcome{}, err
		}
	}
	if p.spec.Class.Acts() {
		p.history, err = s.history(ctx, p)
		if err != nil {
			return core.ToolOutcome{}, err
		}
	}
	call, held, err := s.record(ctx, caller, p)
	if err != nil {
		return core.ToolOutcome{}, err
	}
	history := p.history
	if caller.Actor.Kind != domain.ActorAgent {
		history = "" // it covers every incident
	}
	switch call.Status {
	case domain.CallDenied:
		return core.ToolOutcome{CallID: call.ID, Status: call.Status, Ran: call.Ran, Output: "This was denied. " + call.DecisionWhy, IsError: true}, nil
	case domain.CallPendingApproval, domain.CallApproved:
		text := waitingText(call, held)
		if call.Status == domain.CallApproved {
			text = startingText(call)
		}
		if p.draft != nil && p.draft.change.Warning != "" {
			text += " " + p.draft.change.Warning
		}
		return core.ToolOutcome{CallID: call.ID, Status: call.Status, Ran: call.Ran, History: history, Output: text}, nil
	}
	// From here on the call runs whether or not the caller is still there to hear about
	// it, so that what it did is always written down.
	done, res, err := s.run(context.WithoutCancel(ctx), call, p.tool)
	if err != nil {
		s.Log.Error("a call's result couldn't be saved, so it will be settled at its deadline", "call", call.ID, "tool", call.Tool, "error", err)
		return core.ToolOutcome{CallID: call.ID, Status: call.Status, Ran: call.Ran, Output: lostText, IsError: true}, nil
	}
	out := outcomeOf(done, res.untrusted)
	out.History = history
	if out.Next, err = s.outlook(ctx, done); err != nil {
		s.Log.Error("couldn't say when an action can be judged", "call", call.ID, "tool", call.Tool, "error", err)
	}
	return out, nil
}

// Preview says what policy would decide, without recording or running anything.
func (s *Service) Preview(ctx context.Context, caller core.ToolCaller, name string, raw json.RawMessage) (core.PolicyDecision, error) {
	p, err := s.prepare(ctx, caller, name, raw)
	if err != nil {
		return core.PolicyDecision{}, err
	}
	incident, err := s.incident(ctx, p.incidentID)
	if err != nil {
		return core.PolicyDecision{}, err
	}
	return s.decide(ctx, caller.Actor, p, incident, caller.Mode)
}

// record decides on a call and writes the decision down, in one transaction that no
// other call of the same incident can interleave with. That is what makes limits hold
// when two calls race. held reports that the person asked won't see it until their
// hours start.
func (s *Service) record(ctx context.Context, caller core.ToolCaller, p prepared) (call domain.ToolCall, held bool, err error) {
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		if p.incidentID != "" {
			if err := s.Store.LockToolCalls(ctx, p.incidentID); err != nil {
				return err
			}
		}
		incident, decision, err := s.consider(ctx, caller, p)
		if err != nil {
			return err
		}
		if p.spec.Name == propose && p.draft == nil && decision.Effect != domain.EffectDeny {
			return domain.Conflict("What's allowed changed just now. Ask again.")
		}
		// Even if it would be allowed by now: otherwise it could run here, and again once
		// somebody approves the one that's waiting.
		if p.draft == nil && incident != nil && caller.Actor.Kind != domain.ActorUser && decision.Effect != domain.EffectDeny {
			waiting, found, err := s.alreadyWaiting(ctx, p)
			if err != nil || found {
				call = waiting
				call.DecisionWhy = "The same request was already made." // the row's own also has the history
				return err
			}
		}
		if decision.Effect == domain.EffectAsk && caller.Actor.Kind != domain.ActorUser && p.spec.Name == "run_command" {
			if err := s.askedBefore(ctx, *incident, p.args); err != nil {
				return err
			}
		}
		if decision.Effect == domain.EffectAsk && p.spec.Name == clearCheck {
			if p.history, err = s.askToClear(ctx, *incident, p.args); err != nil {
				return err
			}
		}
		if decision.Effect == domain.EffectAsk && p.limits.Asks() && !p.spec.Class.Acts() {
			if n, err := s.Store.PendingReads(ctx, p.incidentID); err != nil {
				return err
			} else if n >= mostReads {
				return domain.Conflict("%d requests to read something wait for a person already. Wait for those first.", n)
			}
		}
		if domain.IsCommand(p.spec.Name) && decision.Effect != domain.EffectDeny {
			if waiting, err := s.Store.CommandOutstanding(ctx, p.incidentID); err != nil {
				return err
			} else if waiting {
				return domain.Conflict("Wait for the previous command’s result before proposing another.")
			}
		}
		call = s.newCall(caller, p, decision)
		if p.history != "" && call.Status == domain.CallPendingApproval {
			call.DecisionWhy += " " + p.history
		}
		if err := s.Store.InsertToolCall(ctx, &call); err != nil {
			return err
		}
		call.DecisionWhy = decision.Why // the history is for the approver, and Invoke says who else hears it
		signs := false
		if decision.ByRunning {
			if signs, err = s.mustSign(ctx, caller.Actor.ID); err != nil {
				return err
			}
		}
		bind := call.Status == domain.CallPendingApproval || call.GrantID != "" || signs
		if p.spec.ScriptRevision != "" {
			if err := s.Store.BindScript(ctx, call, call.RunnerVersion(p.spec.ScriptRevision)); err != nil {
				return err
			}
		}
		if p.limits.Asks() && call.Status != domain.CallDenied {
			if err := s.Store.BindScript(ctx, call, call.Bound(p.session)); err != nil {
				return err
			}
		}
		if bind && p.tool.external {
			if err := s.Store.BindToolServer(ctx, call); err != nil {
				return err
			}
		}
		if p.tool.keys && call.Status != domain.CallDenied {
			_, version, err := s.storeVersion(ctx, call.Args)
			if err != nil {
				return err
			}
			if err := s.Store.BindScript(ctx, call, version); err != nil {
				return err
			}
		}
		if p.tool.repository && (bind || call.Status == domain.CallApproved) {
			if err := s.Store.BindRepository(ctx, call); err != nil {
				return err
			}
		}
		if signs {
			// Without it the transaction ends here, and there never was a call.
			bound, err := s.Store.CallServerVersion(ctx, call.ID)
			if err != nil {
				return err
			}
			if p.limits.Asks() {
				bound = p.session // what's stored has the call's ID in it
			}
			signed, err := s.signedRun(call, incident, p.runnerName(), bound, caller.Signed)
			if err != nil {
				return err
			}
			if err := s.auditSigned(ctx, call, signed); err != nil {
				return err
			}
		}
		if p.draft != nil && call.Status != domain.CallDenied {
			if err := s.saveChange(ctx, call, p.draft); err != nil {
				return err
			}
		}
		if err := s.changed(ctx, call); err != nil {
			return err
		}
		switch decision.Effect {
		case domain.EffectDeny:
			return s.note(ctx, caller.Actor, call, domain.TimelineTool, call.ActionName(p.runnerName())+" was denied", decision.Why+"\n"+call.ArgumentLines())
		case domain.EffectAsk:
			held, err = s.requestApproval(ctx, caller.Actor, call, p.runnerName())
			return err
		}
		return nil
	})
	return call, held, err
}

// consider decides on a call as things are now. They stay so only under the lock that record takes.
func (s *Service) consider(ctx context.Context, caller core.ToolCaller, p prepared) (*domain.Incident, core.PolicyDecision, error) {
	if err := s.runIsLive(ctx, caller, p.incidentID); err != nil {
		return nil, core.PolicyDecision{}, err
	}
	incident, err := s.incident(ctx, p.incidentID)
	if err != nil {
		return nil, core.PolicyDecision{}, err
	}
	if incident != nil && incident.MergedInto != nil {
		return nil, core.PolicyDecision{}, incident.CheckMerged()
	}
	d, err := s.currentDecision(ctx, caller.Actor, caller.RunID, p, incident)
	return incident, d, err
}

// alreadyWaiting finds the same call waiting for approval. One that can't be approved any
// more, such as a stopped run's, is ended here instead: the tick would soon do that, and
// the new caller would wait for an answer that never comes.
func (s *Service) alreadyWaiting(ctx context.Context, p prepared) (domain.ToolCall, bool, error) {
	call, err := s.Store.PendingToolCall(ctx, p.incidentID, p.spec.Name, p.runnerID(), string(p.args))
	if errors.Is(err, domain.ErrNotFound) {
		return call, false, nil
	}
	if err != nil {
		return call, false, err
	}
	err = s.over(ctx, call)
	var no refused
	if errors.As(err, &no) {
		return call, false, s.cancel(ctx, call, no)
	}
	if err == nil && s.expired(call) {
		return call, false, s.expire(ctx, call)
	}
	if err == nil {
		_, err = s.recall(ctx, call)
	}
	if errors.As(err, &no) {
		return call, false, s.replace(ctx, call, no)
	}
	return call, err == nil, err
}

func (s *Service) newCall(caller core.ToolCaller, p prepared, d core.PolicyDecision) domain.ToolCall {
	call := domain.ToolCall{
		IncidentID: optional(p.incidentID), RunID: optional(caller.RunID), Actor: caller.Actor,
		Tool: p.spec.Name, Class: p.spec.Class, Args: p.args, Reason: p.reason, RunnerID: optional(p.runnerID()),
		Decision: d.Effect, DecisionWhy: d.Why, RuleID: d.RuleID, GrantID: d.GrantID,
	}
	now := s.Clock.Now()
	switch d.Effect {
	case domain.EffectAllow:
		if p.draft != nil {
			call.Status = domain.CallApproved // the tick follows it from here, as if a person had decided
			break
		}
		deadline := now.Add(timeLimit(p.spec))
		call.Status, call.StartedAt, call.DeadlineAt = domain.CallRunning, &now, &deadline
	case domain.EffectAsk:
		call.Status = domain.CallPendingApproval
	default:
		call.Status, call.FinishedAt = domain.CallDenied, &now
	}
	return call
}

// decide is policy plus the two rules that depend on who is asking.
func (s *Service) decide(ctx context.Context, actor domain.Actor, p prepared, incident *domain.Incident, mode domain.Mode) (core.PolicyDecision, error) {
	if actor.Kind == domain.ActorAgent {
		sw, err := s.Store.HoldResponderSwitch(ctx)
		if err != nil {
			return core.PolicyDecision{}, err
		}
		if sw.Stopped(actor.ID) {
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: "The responder was switched off from the command line."}, nil
		}
	}
	if p.limits.Never() {
		return core.PolicyDecision{Effect: domain.EffectDeny, Why: p.ruledOut()}, nil
	}
	machine := actor.Kind == domain.ActorAgent || actor.Kind == domain.ActorToken
	open := incident != nil && incident.Status.Open()
	if (machine || p.spec.Name == propose) && !open && p.spec.Class.Acts() {
		return core.PolicyDecision{Effect: domain.EffectDeny, Why: whyNoIncident(incident)}, nil
	}
	components, err := s.components(ctx, incident)
	if err != nil {
		return core.PolicyDecision{}, err
	}
	failed := false
	if machine && p.spec.Class.Acts() {
		if failed, err = s.Store.JustFailed(ctx, *incident, domain.ToolCall{Tool: p.spec.Name, Args: p.args, RunnerID: optional(p.runnerID())}); err != nil {
			return core.PolicyDecision{}, err
		}
	}
	mustAsk := p.mustAsk()
	d, err := s.Policy.Evaluate(ctx, core.PolicyRequest{
		Tool: p.spec, Args: p.texts, Target: p.target, RunnerID: p.runnerID(), RunnerName: p.runnerName(),
		Incident: incident, Components: components, Mode: mode, CallID: p.callID, JustFailed: failed, MustAsk: mustAsk,
	})
	if err == nil && domain.IsCommand(p.spec.Name) && d.Effect != domain.EffectDeny {
		if !open {
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: whyNoIncident(incident)}, nil
		}
		if incident.OwnerKind == domain.OwnerUser {
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: personLeads}, nil
		}
		if failed {
			mustAsk = "This just ran and didn't help. " + mustAsk
		}
		return onlyByRule(d, mustAsk, p.takesSecrets()), nil
	}
	if err == nil && p.spec.Name == domain.SuggestRule && d.Effect == domain.EffectAsk {
		// Nobody is asked whether it may suggest something, because the suggestion asks them.
		return core.PolicyDecision{Effect: domain.EffectAllow, RuleID: d.RuleID, Why: "A suggestion changes nothing until an admin approves it."}, nil
	}
	if err == nil && d.Effect == domain.EffectAllow && d.Counted && incident == nil && machine {
		// Left out, the incident would take the limit with it.
		return core.PolicyDecision{Effect: domain.EffectDeny, RuleID: d.RuleID, Why: "The rule that allows this counts how often in one incident, so name one."}, nil
	}
	if err == nil && p.tool.keys && d.Effect != domain.EffectDeny {
		why, err := s.maySearch(ctx, p, incident)
		if err != nil {
			return core.PolicyDecision{}, err
		}
		if why != "" {
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: why}, nil
		}
	}
	if n := p.tool.request; err == nil && n != nil && n.request.Ask != "policy" && d.Effect != domain.EffectDeny {
		if !open {
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: whyNoIncident(incident)}, nil
		}
		return core.PolicyDecision{Effect: domain.EffectAsk, Why: domain.RequestApproval}, nil
	}
	if err == nil && p.spec.Name == propose && d.Effect != domain.EffectDeny {
		return onlyByRule(d, mustAsk, false), nil
	}
	if err != nil || d.Effect != domain.EffectAsk {
		return d, err
	}
	if actor.Kind == domain.ActorUser {
		d.Effect, d.Why, d.ByRunning = domain.EffectAllow, "You're signed in, so running it yourself is the approval.", true
	}
	if machine && !open {
		d.Effect, d.Why = domain.EffectDeny, "This needs a person's approval. "+whyNoIncident(incident)
	}
	return d, nil
}

// onlyByRule is the decision on a tool that otherwise always asks. A rule can allow it that pins
// what matters, and a standing approval can't. A secret always takes a person.
func onlyByRule(d core.PolicyDecision, mustAsk string, secret bool) core.PolicyDecision {
	if d.Pinned && d.GrantID == "" && !secret {
		return d
	}
	return core.PolicyDecision{Effect: domain.EffectAsk, RuleID: d.RuleID, Why: mustAsk}
}

const personLeads = "A person leads this incident, so commands are off until they hand it back."

func whyNoIncident(incident *domain.Incident) string {
	if incident != nil {
		return fmt.Sprintf("Incident %d is resolved, so nobody is waiting to approve or check an action on it.", incident.Number)
	}
	return "Actions are only possible on an open incident, so name one."
}

const (
	actionLimit  = "You've reached the action limit for this run. A person has been asked to take over."
	actionsTaken = "The last actions you may take in this run are already approved or running. Wait for their results first."
)

// currentDecision reads the limits and mode together. A call already approved
// has reserved its place, so only new calls and pending approvals pass a run ID.
func (s *Service) currentDecision(ctx context.Context, actor domain.Actor, runID string, p prepared, incident *domain.Incident) (core.PolicyDecision, error) {
	set, err := s.Settings.Settings(ctx)
	if err != nil {
		return core.PolicyDecision{}, err
	}
	if runID != "" && p.spec.Name == domain.SearchWeb && set.Responder.MaxCostUSD > 0 {
		busy, err := s.Store.Searching(ctx, runID, p.callID)
		if err != nil {
			return core.PolicyDecision{}, err
		}
		if busy {
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: "Wait for the current web search to finish."}, nil
		}
	}
	if runID != "" && p.spec.Class.Acts() {
		n, err := s.Store.ReservedRunActions(ctx, runID)
		if err != nil {
			return core.PolicyDecision{}, err
		}
		if n >= set.Responder.MaxActions {
			// The responder hands over once that many have finished, and one of these may yet
			// be dropped before it runs.
			why := actionLimit
			if n, err = s.Store.CountRunActions(ctx, runID); err != nil {
				return core.PolicyDecision{}, err
			}
			if n < set.Responder.MaxActions {
				why = actionsTaken
			}
			return core.PolicyDecision{Effect: domain.EffectDeny, Why: why}, nil
		}
	}
	mode := set.Responder.Mode
	if incident != nil && incident.OwnerKind == domain.OwnerUser {
		mode = domain.ModeObserve
	}
	return s.decide(ctx, actor, p, incident, mode)
}

// runIsLive refuses a run that ended, or went on to another attempt, while its call was
// on the way. Both take the tool-call lock too, so neither happens until this is recorded.
func (s *Service) runIsLive(ctx context.Context, caller core.ToolCaller, incidentID string) error {
	if caller.RunID == "" {
		return nil
	}
	run, err := s.Store.Run(ctx, caller.RunID)
	if err != nil {
		return err
	}
	if run.IncidentID != incidentID {
		return domain.ErrForbidden
	}
	if run.TokenHash == nil || *run.TokenHash != caller.TokenHash {
		return fmt.Errorf("%w: this run has ended or was taken over", domain.ErrForbidden)
	}
	return nil
}

// incident reads an incident, or returns nil when there is none to read.
func (s *Service) incident(ctx context.Context, incidentID string) (*domain.Incident, error) {
	if incidentID == "" {
		return nil, nil
	}
	incident, err := s.Store.Incident(ctx, incidentID)
	if err != nil {
		return nil, err
	}
	return &incident, nil
}

// components returns every component of an incident, recovered ones too: a rule that
// protects one must not stop applying because its check went green.
func (s *Service) components(ctx context.Context, incident *domain.Incident) ([]domain.Component, error) {
	if incident == nil || len(incident.Components) == 0 {
		return nil, nil
	}
	byID, err := s.componentsByID(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]domain.Component, 0, len(incident.Components))
	for _, ic := range incident.Components {
		if c, ok := byID[ic.ComponentID]; ok {
			list = append(list, c)
		}
	}
	return list, nil
}

func (s *Service) componentsByID(ctx context.Context) (map[string]domain.Component, error) {
	list, err := s.Store.Components(ctx)
	byID := make(map[string]domain.Component, len(list))
	for _, c := range list {
		byID[c.ID] = c
	}
	return byID, err
}

// changed tells everyone watching that a call moved.
func (s *Service) changed(ctx context.Context, c domain.ToolCall) error {
	if c.Tool == propose && (c.Status == domain.CallCancelled || c.Status == domain.CallExpired || c.Status == domain.CallRejected) {
		ch, err := s.Store.Change(ctx, c.ID)
		if err != nil {
			return err
		}
		if ch.State == "waiting" {
			ch.State = "withdrawn"
			ch.Sentence = cmp.Or(c.Output, "The approval request was cancelled.")
			if c.Status == domain.CallExpired {
				ch.Sentence = "The approval request expired."
			}
			if c.Status == domain.CallRejected {
				ch.Sentence = "An admin rejected the change."
			}
			if err = s.Store.MoveChange(ctx, ch, time.Time{}); err != nil {
				return err
			}
			if err = s.note(ctx, domain.System, c, domain.TimelineApproval, ch.Title, ch.Sentence); err != nil {
				return err
			}
		}
	}
	return s.Publisher.Publish(ctx, core.EventToolCallChanged, deref(c.IncidentID), c.ID, map[string]string{"status": string(c.Status)})
}

// note writes a timeline entry about a call. Calls outside an incident have no timeline.
func (s *Service) note(ctx context.Context, by domain.Actor, c domain.ToolCall, kind domain.TimelineKind, title, body string) error {
	if c.IncidentID == nil {
		return nil
	}
	_, err := s.Incidents.Note(ctx, by, *c.IncidentID, core.TimelineNote{
		Kind: kind, Title: title, Body: body, Data: map[string]any{"toolCallId": c.ID},
	})
	return err
}

func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func (s *Service) history(ctx context.Context, p prepared) (string, error) {
	rows, err := s.Store.RecentActions(ctx, p.spec.Name, p.runnerID())
	if err != nil {
		return "", err
	}
	req := core.PolicyRequest{Tool: p.spec, Args: p.texts, Target: p.target, RunnerID: p.runnerID()}
	own := func(args string) string {
		c := domain.ToolCall{Tool: p.spec.Name, Args: json.RawMessage(args)}
		c.ShowRequest() // the settings may have changed since
		return string(c.Args)
	}
	count := 0
	var last string
	for _, row := range rows {
		if p.spec.TargetArg != "" {
			same, err := policy.SameTarget(json.RawMessage(row.Args), req)
			if err != nil {
				return "", err
			}
			if !same {
				continue
			}
		} else if own(row.Args) != own(string(p.args)) {
			continue
		}
		if count == 0 {
			last = fmt.Sprintf("The latest at %s %s.", row.At.UTC().Format("15:04 UTC"), row.Status)
		}
		count++
	}
	if count == 0 {
		return "This action hasn't run on this target in the last day.", nil
	}
	return fmt.Sprintf("Runs on this target in the last day: %d. %s", count, last), nil
}
