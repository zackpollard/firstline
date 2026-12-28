package tools

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

const (
	platformLimit = 30 * time.Second
	externalLimit = 2 * time.Minute
	readLimit     = time.Minute
	actLimit      = 5 * time.Minute

	// resultMargin is left at the end of a call's time for its result to travel back,
	// so a slow tool is reported as slow rather than as lost.
	resultMargin = 10 * time.Second
	// saveLimit bounds writing a result down once the caller may be gone.
	saveLimit = 15 * time.Second
)

const (
	lostText   = "Firstline lost track of this call. It may have run, so check before repeating it."
	unsentText = "It didn't run. Firstline gave up on it before it reached the runner."
)

// timeLimit is how long a call may take before it's given up as lost.
func timeLimit(spec domain.ToolSpec) time.Duration {
	name, class := spec.Name, spec.Class
	switch {
	case domain.IsCommand(name):
		return runnerproto.Timeout(name) + resultMargin
	case name == propose:
		return 30 * time.Minute
	case class == domain.ClassPlatform:
		return platformLimit
	case name == domain.SearchWeb, isExternal(name):
		return externalLimit
	case strings.HasPrefix(name, scriptPrefix):
		ms := spec.ScriptTimeoutMS
		if ms <= 0 {
			return runnerproto.DefaultScriptTimeout + resultMargin
		}
		return time.Duration(min(ms, runnerproto.MaxScriptTimeout.Milliseconds()))*time.Millisecond + resultMargin
	case class == domain.ClassRead:
		return readLimit
	default:
		return actLimit
	}
}

// result is how a call ended.
type result struct {
	status    domain.ToolCallStatus
	output    string
	untrusted bool
	ran       domain.ToolRan
}

func succeeded(output string, untrusted bool) result {
	return result{status: domain.CallSucceeded, ran: domain.RanYes, output: output, untrusted: untrusted}
}

func failed(output string, untrusted bool) result {
	return result{status: domain.CallFailed, ran: domain.RanYes, output: output, untrusted: untrusted}
}

// answered is a result that came back from a runner or a server.
func answered(output string, isError bool) result {
	if isError {
		return failed(output, true)
	}
	return succeeded(output, true)
}

func notRun(why refused) result {
	return result{status: domain.CallCancelled, ran: domain.RanNo, output: "This wasn't run, because " + why.Error() + "."}
}

func lost() result {
	res := failed(lostText, false)
	res.ran = domain.RanUnknown
	return res
}

// run carries out a call that has been recorded as running, and records how it ended.
// When ctx ends first, the call is left as it is: the tick settles it later from what
// the runner reports.
func (s *Service) run(ctx context.Context, call domain.ToolCall, t tool) (domain.ToolCall, result, error) {
	limit := call.DeadlineAt.Sub(s.Clock.Now()) - resultMargin
	if t.platform != nil {
		// Only the database is involved, so there is nothing to gain from stopping halfway.
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
		defer cancel()
		return s.runPlatform(detached, call, t.platform)
	}
	var no refused
	if err := s.switchedOff(ctx, call); errors.As(err, &no) {
		return s.finish(ctx, call, notRun(no))
	} else if err != nil {
		return call, lost(), err
	}
	res := s.reach(ctx, limit, call, t)
	if res.ran == domain.RanUnknown && ctx.Err() != nil {
		return call, res, ctx.Err()
	}
	return s.finish(ctx, call, res)
}

// reach runs a call on a runner, a connected server or a secret store. limit is how long the tool may take.
func (s *Service) reach(ctx context.Context, limit time.Duration, call domain.ToolCall, t tool) (res result) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Error("a tool call panicked", "call", call.ID, "tool", call.Tool, "panic", r, "stack", string(debug.Stack()))
			res = lost()
		}
	}()
	var out core.RunnerResult
	var err error
	if domain.IsWebTool(call.Tool) || t.external || t.repository || t.request != nil || t.keys {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		if domain.IsWebTool(call.Tool) {
			return s.useWeb(ctx, call, t)
		} else if t.request != nil {
			out, err = s.Requests.Call(ctx, call, func(ctx context.Context) error {
				// The transaction keeps the responder's switch as it is until all of this is checked.
				return s.Store.Tx(ctx, func(ctx context.Context) error { _, err := s.stillAllowed(ctx, call); return err })
			})
			err = asRefused(err)
		} else if t.keys {
			out, err = s.searchKeys(ctx, call)
		} else if t.repository {
			out, err = s.readRepository(ctx, call)
		} else {
			var version string
			version, err = s.Store.CallServerVersion(ctx, call.ID)
			if err == nil {
				out, err = s.External.Call(ctx, call.Tool, call.Args, version, func(ctx context.Context) error { return s.switchedOff(ctx, call) })
			} else {
				out.NotSent = true
			}
		}
	} else {
		// The runner stops the tool at its limit, and what it says then still has to get here.
		ctx, cancel := context.WithTimeout(ctx, limit+resultMargin)
		defer cancel()
		out, err = s.Runners.Call(ctx, *call.RunnerID, call.ID, call.Tool, call.Args, limit)
	}
	return ended(out, err)
}

// ended turns what came back for a call into its result.
func ended(out core.RunnerResult, err error) result {
	if out.NotSent {
		var no refused
		if errors.As(err, &no) {
			return notRun(no)
		}
		res := failed(out.Output, true)
		res.ran = domain.RanNo
		if err != nil {
			res.output = res.ran.FailureNotice() + " " + err.Error()
		}
		return res
	}
	if err != nil {
		res := failed("The call didn't complete: "+err.Error()+"\n"+domain.RanUnknown.FailureNotice(), true)
		res.ran = domain.RanUnknown
		return res
	}
	return answered(out.Output, out.IsError)
}

// readRepository reads with the settings that a person approved, if one did.
func (s *Service) readRepository(ctx context.Context, call domain.ToolCall) (core.RunnerResult, error) {
	version, err := s.Store.CallServerVersion(ctx, call.ID)
	if err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	return s.Repositories.Call(ctx, call.Tool, call.Args, version)
}

// runPlatform runs one of Firstline's own tools. What it changes and its result are
// committed together, so a call that isn't recorded as done has changed nothing.
func (s *Service) runPlatform(ctx context.Context, call domain.ToolCall, p *platformTool) (domain.ToolCall, result, error) {
	var done domain.ToolCall
	var res result
	err := s.Store.RetryTx(ctx, func(ctx context.Context) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
			}
		}()
		if err := s.switchedOff(ctx, call); err != nil {
			return err
		}
		read := s.incident
		if p.needsOpen {
			read = s.holdOpen
		}
		incident, err := read(ctx, deref(call.IncidentID))
		if err != nil {
			return err
		}
		answer, err := p.run(ctx, platformCall{call: call, incident: incident})
		if err != nil {
			return err
		}
		res = succeeded(answer.text, answer.untrusted)
		done, err = s.finishIn(ctx, call, &res)
		return err
	})
	if err == nil {
		return done, res, nil
	}
	var no refused
	if errors.As(err, &no) {
		return s.finish(ctx, call, notRun(no))
	}
	return s.finish(ctx, call, s.platformFailure(call, err))
}

// holdOpen reads an incident that has to stay open until the transaction ends. It takes the
// checks first, as everyone does, because resolving needs those too.
func (s *Service) holdOpen(ctx context.Context, incidentID string) (*domain.Incident, error) {
	if _, err := s.Store.IncidentChecksForChange(ctx, incidentID, nil); err != nil {
		return nil, err
	}
	incident, err := s.Store.IncidentForChange(ctx, incidentID)
	if err != nil {
		return nil, err
	}
	if err := incident.CheckMerged(); err != nil {
		return nil, err
	}
	if !incident.Status.Open() {
		return nil, domain.Invalid("", "Incident %d is resolved, so this no longer applies.", incident.Number)
	}
	return &incident, nil
}

// platformFailure says what went wrong in a way the model can act on. Conflicts name
// checks and other things outsiders named, so they count as data.
func (s *Service) platformFailure(call domain.ToolCall, err error) result {
	var invalid *domain.InvalidError
	switch {
	case errors.As(err, &invalid):
		return failed(invalid.Error(), false)
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrForbidden):
		return failed(err.Error(), true)
	default:
		s.Log.Error("a platform tool failed", "call", call.ID, "tool", call.Tool, "error", err)
		return failed("Firstline couldn't do this because of a problem on its side. Nothing was changed.", false)
	}
}

// A read can finish after a merge. Keep the stored
// call on its incident and report the result in the room that's still open.
func (s *Service) resultRoom(ctx context.Context, call *domain.ToolCall) error {
	if call.IncidentID == nil {
		return nil
	}
	id := *call.IncidentID
	if err := s.Store.LockToolCalls(ctx, id); err != nil {
		return err
	}
	if parent, err := s.Store.MergeParent(ctx, id); err != nil || parent == "" {
		return err
	}
	to, err := s.Store.MergedInto(ctx, id)
	if to != nil {
		call.IncidentID = &to.ID
	}
	return err
}

// finish records a result in its own transaction, which the caller going away doesn't
// cancel. If the call was settled meanwhile, that stands.
func (s *Service) finish(ctx context.Context, call domain.ToolCall, res result) (domain.ToolCall, result, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
	defer cancel()
	var done domain.ToolCall
	err := s.Store.Tx(ctx, func(ctx context.Context) (err error) {
		if err := s.lookAgain(ctx, call, res); err != nil {
			return err
		}
		if err := s.resultRoom(ctx, &call); err != nil {
			return err
		}
		done, err = s.finishIn(ctx, call, &res)
		return err
	})
	if errors.Is(err, domain.ErrConflict) {
		done, err = s.Store.ToolCall(ctx, call.ID)
		return done, result{status: done.Status, ran: done.Ran, output: done.Output, untrusted: true}, err
	}
	return done, res, err
}

// finishIn records a result in the transaction in ctx: the call, its timeline entry, and the
// message that tells the responder, if it was told to carry on meanwhile. If nobody heard an answer
// but the runner has left one, that answer is the result.
func (s *Service) finishIn(ctx context.Context, call domain.ToolCall, res *result) (domain.ToolCall, error) {
	// The runner's row always comes first, so that every transaction that ends a call takes
	// its rows in the same order.
	if res.ran == domain.RanUnknown {
		// If it was never sent, it must not be from now on: somebody may repeat it.
		if err := s.Store.WithdrawRunnerCall(ctx, call.ID, unsentText); err != nil {
			return call, err
		}
	}
	output, outputIsError, left, err := s.Store.ToolCallRunnerResult(ctx, call.ID)
	if err != nil {
		return call, err
	}
	if left && res.ran == domain.RanUnknown && isRequest(call.Tool) {
		*res = requestResult(output, outputIsError)
	} else if left && res.ran == domain.RanUnknown {
		*res = answered(output, outputIsError)
		if outputIsError {
			row, err := s.Store.RunnerDispatch(ctx, call.ID)
			if err != nil {
				return call, err
			}
			if row.Withdrawn() {
				res.ran = domain.RanNo
			}
		}
	}
	if domain.IsCommand(call.Tool) && res.status == domain.CallFailed && res.ran == domain.RanYes {
		res.ran = runnerproto.CommandRan(res.output)
	}
	res.output = cleanOutput(res.output)
	isError := res.status != domain.CallSucceeded
	if err := s.Store.FinishToolCall(ctx, call.ID, res.status, res.ran, res.output, isError); err != nil {
		return call, err
	}
	now := s.Clock.Now()
	call.Status, call.Ran, call.Output, call.IsError, call.FinishedAt = res.status, res.ran, res.output, isError, &now
	if err := s.Store.DropToolCallRunnerOutput(ctx, call.ID); err != nil {
		return call, err
	}
	if err := s.changed(ctx, call); err != nil {
		return call, err
	}
	runner, err := s.runnerName(ctx, call)
	if err != nil {
		return call, err
	}
	approved := call.DecidedAt != nil || call.Merges()
	// What a platform tool did is already on the timeline, written by the service it used.
	if call.Class != domain.ClassPlatform || approved {
		if err := s.note(ctx, call.Actor, call, domain.TimelineTool, call.ActionName(runner)+" "+endedAs(call), call.ArgumentLines()); err != nil {
			if call.Tool == "merge_incidents" && errors.Is(err, domain.ErrConflict) {
				return call, nil // the merge itself ended this run
			}
			return call, err
		}
	}
	if !approved {
		return call, nil
	}
	return call, s.tellResult(ctx, call, runner, *res)
}

func endedAs(call domain.ToolCall) string {
	switch {
	case call.Status == domain.CallSucceeded:
		return "finished"
	case call.Status == domain.CallCancelled, call.Ran == domain.RanNo:
		return "wasn't run"
	case call.CommandLost():
		return "may have run"
	default:
		return "failed"
	}
}

// runnerName is the name of a call's runner, or "" when it has none or it was deleted.
func (s *Service) runnerName(ctx context.Context, call domain.ToolCall) (string, error) {
	if call.RunnerID == nil {
		return "", nil
	}
	r, err := s.Store.Runner(ctx, *call.RunnerID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return r.Name, err
}

// tellResult queues the outcome of an approved call for the responder.
func (s *Service) tellResult(ctx context.Context, call domain.ToolCall, runner string, res result) error {
	notice := fmt.Sprintf("%s (call %s) was approved", call.ActionName(runner), call.ID)
	if call.DecidedAt == nil {
		notice = fmt.Sprintf("%s (call %s) was allowed by a rule", call.ActionName(runner), call.ID)
	}
	switch {
	case res.status == domain.CallSucceeded:
		notice += " and finished."
	case res.status == domain.CallCancelled:
		notice += " but not run."
	case call.CommandLost():
		notice += ", and nobody knows how it ended."
	default:
		notice += " but failed."
	}
	if res.status == domain.CallFailed && res.untrusted {
		notice += " " + call.Ran.FailureNotice()
	}
	data := argumentsOf(call)
	if res.untrusted {
		data += "\n\n" + res.output
	} else {
		notice += " " + res.output
	}
	next, err := s.outlook(ctx, call)
	if err != nil {
		return err
	}
	if next != "" {
		notice += "\n" + next
	}
	return s.tell(ctx, call, "", notice, data)
}

// tell sends the responder a notice about a call. The notice is Firstline's own words
// and perhaps the author's comment; data, which is neither, goes in a block marked as
// untrusted.
func (s *Service) tell(ctx context.Context, call domain.ToolCall, author, notice, data string) error {
	if call.IncidentID == nil {
		return nil
	}
	if call.RunID == nil {
		notice = "An API client asked for this, not you. " + notice
	}
	return s.Conversation.Send(ctx, domain.Message{
		IncidentID: *call.IncidentID, Direction: domain.ToAgent, Kind: domain.MessageApproval,
		AuthorID: author, RefID: call.ID, Body: notice + "\n" + redact.Untrusted("tool "+call.Tool, data),
	})
}
