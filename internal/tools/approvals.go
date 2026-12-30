package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

const (
	approvalWindow = 60 * time.Minute
	maxComment     = 4000
)

// refused is why a call can't go ahead, worded to follow "because". It's a conflict,
// not a fault: something changed since the call was made.
type refused string

func (r refused) Error() string { return string(r) }
func (refused) Unwrap() error   { return domain.ErrConflict }

// requestApproval asks for a person, in the transaction that records the call. held
// reports that everyone is out of hours, so nobody will see it yet.
func (s *Service) requestApproval(ctx context.Context, by domain.Actor, call domain.ToolCall, runner string) (held bool, err error) {
	text := call.ApprovalText(runner)
	page, err := s.Pager.Page(ctx, by, core.PageRequest{IncidentID: *call.IncidentID, Kind: domain.ReasonApproval, Text: text, RefID: call.ID})
	return isHeld(page), err
}

func isHeld(p *domain.Page) bool { return p != nil && p.Status == domain.PageHeld }

func (s *Service) approvalList(ctx context.Context, pending []domain.ToolCall) (string, error) {
	var requests []string
	for _, call := range pending {
		runner, err := s.runnerName(ctx, call)
		if err != nil {
			return "", err
		}
		label := words.Of(call, runner).Ask
		var args struct{ Title string }
		if json.Unmarshal(call.Args, &args) == nil && args.Title != "" {
			label = quoted(args.Title)
		}
		requests = append(requests, fmt.Sprintf("%s (call %s) — %s", call.Tool, call.ID, label))
	}
	return redact.Untrusted("approval requests", strings.Join(requests, "\n")), nil
}

// waitingText tells the caller that a person has to decide.
func waitingText(call domain.ToolCall, held bool) string {
	text := call.DecisionWhy + " It's waiting for approval as call " + call.ID + "."
	if held {
		text += " Nobody is in working hours, so it may be a while."
	}
	if call.RunID == nil {
		return text + " get_incident shows when it's decided."
	}
	return text + resultFollows
}

const resultFollows = " The result will arrive as a message, so don't ask again: carry on with something else or end your turn."

// startingText tells the caller that a rule let a change through, which takes minutes to merge.
func startingText(call domain.ToolCall) string {
	text := call.DecisionWhy + " It starts now as call " + call.ID + "."
	if call.RunID == nil {
		return text + " get_incident shows how it ends."
	}
	return text + resultFollows
}

// Decide records a person's answer. The tick runs the call if they said yes.
func (s *Service) Decide(ctx context.Context, userID, callID string, decision core.ApprovalDecision) (*domain.ToolCall, error) {
	decision.Comment = plainText(decision.Comment)
	if utf8.RuneCountInString(decision.Comment) > maxComment {
		return nil, domain.Invalid("comment", "is longer than %d characters", maxComment)
	}
	call, err := s.Store.ToolCall(ctx, callID)
	if err != nil {
		return nil, err
	}
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.Store.LockToolCalls(ctx, deref(call.IncidentID)); err != nil {
			return err
		}
		// Everything the decision rests on is read from here on, after the lock.
		user, err := s.approver(ctx, userID)
		if err != nil {
			return err
		}
		if call, err = s.Store.ToolCall(ctx, callID); err != nil {
			return err
		}
		if call.NeedsAdmin() && user.Role != domain.RoleAdmin && (decision.Approve || call.Merges()) {
			return fmt.Errorf("%w: only an admin can approve this", domain.ErrForbidden)
		}
		if call.Merges() && decision.Grant != nil {
			return domain.Invalid("grant", "approve this change only once")
		}
		if call.Status != domain.CallPendingApproval {
			return s.alreadyDecided(ctx, call)
		}
		if s.expired(call) {
			return domain.Conflict("This approval request expired before anyone decided.")
		}
		if decision.Approve {
			err = s.approve(ctx, user, call, decision)
		} else if err = s.over(ctx, call); err == nil {
			err = s.reject(ctx, user, call, decision.Comment)
		}
		if err != nil {
			return err
		}
		if call, err = s.Store.ToolCall(ctx, callID); err != nil {
			return err
		}
		return s.changed(ctx, call)
	})
	var no refused
	if errors.As(err, &no) {
		return nil, domain.Conflict("This call can't go ahead because %s.", no)
	}
	var conflict *domain.ConflictError
	if errors.Is(err, domain.ErrConflict) && !errors.As(err, &conflict) {
		return nil, domain.Conflict("This call changed while you were deciding. Check its latest status.")
	}
	if err != nil {
		return nil, err
	}
	return &call, nil
}

func (s *Service) alreadyDecided(ctx context.Context, call domain.ToolCall) error {
	if call.DecidedBy == "" {
		if call.Status == domain.CallExpired {
			return domain.Conflict("This approval request expired before anyone decided.")
		}
		if call.Status == domain.CallCancelled {
			if err := s.over(ctx, call); err != nil {
				return err
			}
			if err := s.changedTool(ctx, call); err != nil {
				return err
			}
		}
		return domain.Conflict("This call is no longer waiting for approval. Its status is %s.", call.Status)
	}
	name := call.DecidedBy
	user, err := s.Store.User(ctx, call.DecidedBy)
	if err == nil && user.Name != "" {
		name = user.Name
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if call.Status == domain.CallRejected {
		return domain.Conflict("%s already rejected this call.", name)
	}
	return domain.Conflict("%s already approved this call.", name)
}

// approver checks that the ID belongs to a person who may approve. An API token's ID
// isn't a user's, so a token never gets past here.
func (s *Service) approver(ctx context.Context, userID string) (domain.User, error) {
	user, err := s.Store.User(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && (user.Disabled || !user.Role.Can(domain.RoleResponder)) {
		return user, fmt.Errorf("%w: only a signed-in responder or admin can approve actions", domain.ErrForbidden)
	}
	return user, err
}

func (s *Service) approve(ctx context.Context, user domain.User, call domain.ToolCall, decision core.ApprovalDecision) error {
	p, err := s.stillAllowed(ctx, call)
	if err != nil {
		return err
	}
	var grant *domain.Grant
	if decision.Grant != nil {
		if domain.IsCommand(call.Tool) {
			return domain.Invalid("grant", "approve one command at a time")
		}
		if n := p.tool.request; n != nil && n.request.Ask != "policy" {
			return domain.Invalid("grant", "approve this request only once")
		}
		if grant, err = newGrant(user, call, p, *decision.Grant); err != nil {
			return err
		}
	}
	// Nothing has been written yet, and everything it goes by was read after the lock.
	signed, err := s.signedApproval(ctx, user, call, decision.Comment, decision.Signed, grant)
	if err != nil {
		return err
	}
	if call.Tool == propose {
		c, err := s.Store.Change(ctx, call.ID)
		if err != nil {
			return err
		}
		c.ApprovedBy = user.ID
		c.Sentence = "An admin approved this change. Firstline will check the files again."
		if err = s.Store.MoveChange(ctx, c, time.Time{}); err != nil {
			return err
		}
	}
	if err := s.Store.ApproveToolCall(ctx, call.ID, user.ID); err != nil {
		return err
	}
	if err := s.auditKeys(ctx, user, call, p.runnerName()); err != nil {
		return err
	}
	name, how := call.ActionName(p.runnerName()), ""
	body := decision.Comment
	if grant != nil {
		if err := s.saveGrant(ctx, grant, call); err != nil {
			return err
		}
		body = strings.TrimSpace(body + "\n" + grantText(*grant))
	}
	if signed != nil {
		if err := s.auditSigned(ctx, call, signed); err != nil {
			return err
		}
		how = " with their passkey " + domain.Quote(signed.Passkey.Name)
	}
	if err := s.note(ctx, domain.UserActor(user.ID), call, domain.TimelineApproval, "Approved "+name+how, body); err != nil {
		return err
	}
	if decision.Comment == "" {
		return nil // the result is all the responder needs to hear
	}
	return s.tell(ctx, call, user.ID, fmt.Sprintf("%s (call %s) was approved and its result will follow. The person who approved it says: %s", name, call.ID, decision.Comment),
		"Approved by: "+user.Name+"\n"+argumentsOf(call))
}

func (s *Service) reject(ctx context.Context, user domain.User, call domain.ToolCall, comment string) error {
	if err := s.Store.RejectToolCall(ctx, call.ID, user.ID); err != nil {
		return err
	}
	runner, err := s.runnerName(ctx, call)
	if err != nil {
		return err
	}
	name := call.ActionName(runner)
	if err := s.note(ctx, domain.UserActor(user.ID), call, domain.TimelineApproval, "Rejected "+name, comment); err != nil {
		return err
	}
	text := fmt.Sprintf("%s (call %s) was rejected, so it wasn't run. Don't ask for the same thing again unless something has changed.", name, call.ID)
	if comment != "" {
		text += " The person who rejected it says: " + comment
	}
	return s.tell(ctx, call, user.ID, text, "Rejected by: "+user.Name+"\n"+argumentsOf(call))
}

// stillAllowed checks a recorded call once more before it's approved, and again before it
// runs. Approval settles an ask, so an approved call is refused only if policy denies it now,
// nobody needs it any more, or it's no longer the same thing the approver was shown. One that
// runs without a person's approval has to be allowed still. It asks nobody outside, so it's
// quick and works inside a transaction.
func (s *Service) stillAllowed(ctx context.Context, call domain.ToolCall) (prepared, error) {
	if err := s.over(ctx, call); err != nil {
		return prepared{}, err
	}
	p, err := s.recall(ctx, call)
	if err != nil {
		return prepared{}, err
	}
	if n := p.tool.request; n != nil {
		if _, err := n.reach(ctx, s.Requests); err != nil {
			return prepared{}, err
		}
	}
	incident, err := s.incident(ctx, p.incidentID)
	if err != nil {
		return prepared{}, err
	}
	var runID string
	if call.Status == domain.CallPendingApproval {
		runID = deref(call.RunID)
	}
	d, err := s.currentDecision(ctx, call.Actor, runID, p, incident)
	if err == nil && d.Effect == domain.EffectDeny {
		if d.Why == actionLimit || d.Why == actionsTaken {
			return prepared{}, refused("the responder has reached its action limit")
		}
		return prepared{}, refused("policy doesn't allow it any more: " + strings.TrimSuffix(d.Why, "."))
	}
	if err == nil && call.Status == domain.CallRunning && call.DecidedAt == nil {
		if d.Effect == domain.EffectAsk {
			return prepared{}, refused("a person has to approve it now")
		}
		// The record says which rule stood in for a person, so it can't be another one by now. A
		// person who reads something themselves needs no rule.
		byRule := p.mustAsk() != "" && call.GrantID == "" && d.GrantID == "" && (call.Actor.Kind != domain.ActorUser || domain.IsCommand(call.Tool) || call.Merges())
		if byRule && d.RuleID != call.RuleID {
			return prepared{}, refused("the rule that allowed it doesn't any more")
		}
	}
	return p, err
}

// recall rebuilds a call from its row, or refuses if its tool is no longer the one that
// was asked for. The arguments are exactly the stored ones.
func (s *Service) recall(ctx context.Context, call domain.ToolCall) (prepared, error) {
	p := prepared{callID: call.ID, args: call.Args, reason: call.Reason, incidentID: deref(call.IncidentID)}
	var err error
	if isExternal(call.Tool) {
		p.tool = tool{spec: domain.ToolSpec{Name: call.Tool, Class: call.Class}, external: true}
		p.spec, err = p.tool.spec, s.sameServer(ctx, call)
	} else {
		err = s.recallLocal(ctx, call, &p)
	}
	if err != nil {
		return prepared{}, err
	}
	if p.runner != nil {
		if err := s.sameScript(ctx, call, p.spec, *p.runner); err != nil {
			return prepared{}, err
		}
	}
	// Not even a milder class: the runner only takes the one that was recorded.
	if p.spec.Class != call.Class {
		return prepared{}, refused(fmt.Sprintf("%s was a tool of class %s when this was asked for and is %s now", call.Tool, call.Class, p.spec.Class))
	}
	args, err := parseArgs(call.Args)
	if err != nil {
		return prepared{}, err
	}
	if n := p.tool.request; n != nil {
		if args["_version"] != n.settings.Version(n.request.Name) {
			return prepared{}, refused(requests.ErrChanged)
		}
		if p.runner, err = s.requestRunner(ctx, call, n.request); err != nil {
			return prepared{}, err
		}
		delete(args, "_version")
		delete(args, "_request")
	}
	delete(args, domain.ArgOneTimeKeys)
	if p.texts, err = argTexts(args); err != nil {
		return prepared{}, err
	}
	if call.Tool == propose {
		_, patch, err := s.openChange(ctx, call)
		if err != nil {
			return prepared{}, err
		}
		p.texts["files"] = slices.Sorted(maps.Keys(patch.Files))
		delete(p.texts, "hash")
		if patch.Edits != "" {
			p.texts["edits"] = patch.Edits
		}
	}
	p.target = p.targetText()
	p.judge()
	return p, nil
}

// recallLocal finds a platform tool, or the tool on the runner the call is for.
func (s *Service) recallLocal(ctx context.Context, call domain.ToolCall, p *prepared) error {
	if call.RunnerID != nil {
		r, err := s.Store.Runner(ctx, *call.RunnerID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if r.RevokedAt != nil {
			return refused("the runner " + r.Name + " was revoked")
		}
	}
	t, err := s.find(ctx, call.Tool, deref(call.RunID))
	var invalid *domain.InvalidError
	if errors.As(err, &invalid) || err == nil && (t.platform != nil || t.repository || domain.IsWebTool(call.Tool)) && call.RunnerID != nil {
		return refused(call.Tool + " isn't available any more")
	}
	if err != nil {
		return err
	}
	p.tool, p.spec = t, t.spec
	if t.repository {
		return s.sameRepository(ctx, call)
	}
	if t.platform != nil || t.request != nil || domain.IsWebTool(call.Tool) {
		return nil
	}
	if t.keys {
		return s.sameStore(ctx, call)
	}
	i := slices.IndexFunc(t.runners, func(r domain.Runner) bool { return r.ID == deref(call.RunnerID) })
	if i < 0 {
		return refused("the runner isn't connected or no longer offers " + call.Tool)
	}
	p.runner = &t.runners[i]
	p.spec, _, _ = t.on(p.runner.Name)
	return nil
}

// requestRunner is the runner a request was meant for when somebody asked. It may be offline.
// Another host can have been enrolled under its name since.
func (s *Service) requestRunner(ctx context.Context, call domain.ToolCall, r requests.Request) (*domain.Runner, error) {
	if r.Runner == "" {
		return nil, nil
	}
	runner, err := s.Store.Runner(ctx, deref(call.RunnerID))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, refused("the runner " + r.Runner + " was deleted")
	}
	return &runner, err
}

// sameServer refuses a call to a connected server that was edited since, because it
// might now reach another address or mean something else.
func (s *Service) sameServer(ctx context.Context, call domain.ToolCall) error {
	slug, _, _ := strings.Cut(call.Tool, "__")
	servers, err := s.Store.MCPServers(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(servers, func(m domain.MCPServer) bool { return m.Slug == slug && m.Counts() })
	if i < 0 {
		return refused("the tool server " + slug + " isn't connected any more")
	}
	version, err := s.Store.CallServerVersion(ctx, call.ID)
	if err != nil {
		return err
	}
	if servers[i].UpdatedAt.After(call.RequestedAt) || version != "" && version != store.ServerVersion(servers[i]) {
		return refused("the settings of the tool server " + slug + " changed since this was asked for")
	}
	return nil
}

// sameRepository refuses a call to a repository that was edited or replaced since, because it
// might now read something else.
func (s *Service) sameRepository(ctx context.Context, call domain.ToolCall) error {
	name, now, err := s.Store.CallRepository(ctx, call)
	if err != nil {
		return err
	}
	if now == "" {
		return refused("the repository " + name + " isn't connected any more")
	}
	version, err := s.Store.CallServerVersion(ctx, call.ID)
	if err == nil && version != now {
		return refused("the settings of the repository " + name + " changed since this was asked for")
	}
	return err
}

const (
	incidentResolved refused = "the incident is resolved"
	incidentReopened refused = "the incident was reopened after this request"
	incidentEnded            = "The incident ended before anybody answered."
)

// over returns a refused error when nobody needs a call any more.
func (s *Service) over(ctx context.Context, call domain.ToolCall) error {
	if err := s.switchedOff(ctx, call); err != nil {
		return err
	}
	incident, err := s.incident(ctx, deref(call.IncidentID))
	if err != nil {
		return err
	}
	if domain.IsCommand(call.Tool) {
		if incident == nil || incident.OwnerKind == domain.OwnerUser {
			return refused("the incident is missing or a person has taken over")
		}
		if call.Status != domain.CallPendingApproval && s.expired(call) {
			return refused("the command approval expired")
		}
	}
	if incident != nil && !incident.Status.Open() {
		return incidentResolved
	}
	if incident != nil && call.RequestedAt.Before(incident.ActiveSince) {
		return incidentReopened
	}
	if call.RunID == nil {
		return nil
	}
	run, err := s.Store.Run(ctx, *call.RunID)
	if err == nil && run.Status == domain.RunStopped {
		return refused("a person stopped the responder that asked for it")
	}
	return err
}

// switchedOff returns a refused error for a call of a run that was switched off from the
// command line. If it doesn't, that can't happen before the surrounding transaction ends.
func (s *Service) switchedOff(ctx context.Context, call domain.ToolCall) error {
	if call.RunID == nil {
		return nil
	}
	sw, err := s.Store.HoldResponderSwitch(ctx)
	if err == nil && sw.Stopped(*call.RunID) {
		return refused("the responder was switched off from the command line")
	}
	return err
}

// argumentsOf is the part of a notice that repeats what the caller sent.
func argumentsOf(call domain.ToolCall) string {
	if isRequest(call.Tool) {
		return call.ArgumentLines()
	}
	return "Arguments: " + string(call.Args)
}

// Grants ----------------------------------------------------------------------

// newGrant is a standing approval with a pattern for every argument of the call. The
// ones the approver didn't widen match only the approved value.
func newGrant(user domain.User, call domain.ToolCall, p prepared, patterns map[string]string) (*domain.Grant, error) {
	g := &domain.Grant{IncidentID: p.incidentID, Tool: call.Tool, RunnerID: call.RunnerID, Args: map[string]string{}, CreatedBy: user.ID}
	for name := range patterns {
		if _, ok := p.texts[name]; !ok {
			return nil, domain.Invalid("grant", "%s isn't an argument of the approved call", quoted(name))
		}
	}
	for name, value := range p.texts {
		text, _ := value.(string)
		pattern, widened := patterns[name]
		if !widened {
			g.Args[name] = regexp.QuoteMeta(text)
			continue
		}
		re, err := domain.WholeMatch(pattern)
		if err != nil {
			return nil, domain.Invalid("grant", "the pattern for %s isn't valid: %v", name, err)
		}
		if !re.MatchString(text) {
			return nil, domain.Invalid("grant", "the pattern for %s doesn't match the value being approved", name)
		}
		g.Args[name] = pattern
	}
	return g, nil
}

func (s *Service) saveGrant(ctx context.Context, g *domain.Grant, call domain.ToolCall) error {
	if err := s.Store.InsertGrant(ctx, g); err != nil {
		return err
	}
	if isRequest(call.Tool) || isExternal(call.Tool) || isRepository(call.Tool) || strings.HasPrefix(call.Tool, scriptPrefix) {
		return s.Store.BindGrant(ctx, *g, call)
	}
	return nil
}

func grantText(g domain.Grant) string {
	return "Calls like this are allowed for the rest of the incident, when every argument matches:\n" + patternLines(g)
}

func patternLines(g domain.Grant) string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(g.Args)) {
		pattern, _ := json.Marshal(g.Args[name])
		lines = append(lines, visible(name)+": "+visible(string(pattern)))
	}
	if lines == nil {
		return "It has no arguments."
	}
	return strings.Join(lines, "\n")
}
