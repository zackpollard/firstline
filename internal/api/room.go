package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

type messageBody struct {
	Body string `json:"body" minLength:"1" maxLength:"10000"`
}

type answerBody struct {
	Answer string `json:"answer" minLength:"1" maxLength:"10000"`
}

type decisionBody struct {
	Approve bool               `json:"approve"`
	Comment string             `json:"comment,omitempty" maxLength:"2000"`
	Grant   *map[string]string `json:"grant,omitempty" doc:"Also allow similar calls for the rest of this incident: argument names to regular expressions that must match the whole value. Arguments left out must be the same as in this call."`
}

type pageBody struct {
	Text   string `json:"text" minLength:"1" maxLength:"2000"`
	Urgent bool   `json:"urgent,omitempty" doc:"Ignore working hours"`
}

type invokeInput struct {
	ID   string `path:"id" maxLength:"64"`
	Tool string `path:"tool" maxLength:"128"`
	Body struct {
		Args json.RawMessage `json:"args"`
	}
}

type RoomToolCall struct {
	domain.ToolCall
	OutputCut bool `json:"outputCut,omitempty" doc:"Output stops after 2,000 characters. Get the full call with GET /toolcalls/{id}."`
}

func roomCall(call domain.ToolCall) RoomToolCall {
	const limit = 2000
	n := 0
	for i := range call.Output {
		if n == limit {
			call.Output = call.Output[:i]
			return RoomToolCall{ToolCall: call, OutputCut: true}
		}
		n++
	}
	return RoomToolCall{ToolCall: call}
}

type Room struct {
	Attempts  []store.Attempt           `json:"attempts,omitempty"`
	Lesson    string                    `json:"lesson,omitempty"`
	Practice  bool                      `json:"practice,omitempty" doc:"Somebody staged it, as it last opened. A person says so with the mark_practice tool, and can take it back."`
	Changes   []domain.RepositoryChange `json:"changes,omitempty"`
	Messages  []domain.Message          `json:"messages" doc:"The first 1,000. The rest come from listMessages, after the last one's sequence number."`
	ToolCalls []RoomToolCall            `json:"toolCalls"`
	Questions []domain.Question         `json:"questions"`
	Runs      []domain.Run              `json:"runs"`
	Pages     []domain.Page             `json:"pages"`
	Grants    []domain.Grant            `json:"grants"`
	// Suggestions aren't something the incident waits for.
	Suggestions []core.SuggestedRule `json:"suggestions" doc:"Rules the responder suggested here"`
}

// Waiting is everything that needs a person, across incidents.
type Waiting struct {
	Approvals []domain.ToolCall `json:"approvals"`
	Questions []domain.Question `json:"questions"`
	Pages     []domain.Page     `json:"pages" doc:"Held, active or exhausted pages still awaiting an answer on open incidents, with deliveries from the current round"`
	// Nothing waits for these, so they don't count as needing a person.
	Suggestions []core.SuggestedRule `json:"suggestions" doc:"Open suggestions for a rule. An admin can answer them any time."`
}

type Overview struct {
	Learned         []store.ExperienceLine  `json:"learned,omitempty"`
	GitHubProblem   string                  `json:"githubProblem,omitempty" doc:"A repository needs a GitHub connection. Only admins see this."`
	ConfigProblem   string                  `json:"configProblem" doc:"The current configuration file problem, empty when healthy or for non-admins"`
	ProviderProblem string                  `json:"providerProblem,omitempty" doc:"What is configured for integrations that this version doesn't have, one per line. Only admins see this."`
	Status          domain.ComponentStatus  `json:"status"`
	Components      []domain.Component      `json:"components"`
	Groups          []domain.ComponentGroup `json:"groups"`
	Incidents       []domain.Incident       `json:"incidents" doc:"Open ones"`
	Recent          []domain.Incident       `json:"recent" doc:"Resolved in the last 7 days"`
	Maintenance     []domain.Maintenance    `json:"maintenance" doc:"Active and the next ones, earliest first"`
	LiveRuns        []domain.Run            `json:"liveRuns"`
	Waiting         Waiting                 `json:"waiting"`
	Unmapped        int                     `json:"unmapped" doc:"Checks without a component that would open an incident if they fired. Excludes muted checks and checks with no effective impact."`
	Responder       core.ResponderStatus    `json:"responder"`
}

func (a *API) registerRoom() {
	a.registerLearning()
	handle(a, domain.RoleViewer, tagRoom, http.MethodGet, "/incidents/{id}/repository-changes", "listRepositoryChanges", "Repository changes for this incident", a.roomChanges)
	handle(a, domain.RoleViewer, tagIncidents, http.MethodGet, "/overview", "getOverview", "The state of everything", a.overview)
	handle(a, domain.RoleViewer, tagRoom, http.MethodGet, "/waiting", "getWaiting", "What needs a person", func(ctx context.Context, _ *None) (Waiting, error) { return a.waiting(ctx) })

	handle(a, domain.RoleViewer, tagRoom, http.MethodGet, "/incidents/{id}/room", "getRoom", "Conversation, actions, questions and pages", func(ctx context.Context, in *ByID) (r Room, err error) {
		inc, err := a.Store.Incident(ctx, in.ID)
		if err != nil {
			return r, err
		}
		if r.Attempts, err = a.Store.Attempts(ctx, inc); err != nil {
			return r, err
		}
		if r.Lesson, err = a.Store.Lesson(ctx, inc); err != nil {
			return r, err
		}
		practice, err := a.Store.PracticeRuns(ctx, inc.ID)
		if err != nil {
			return r, err
		}
		r.Practice = practice.Last(inc.ID)
		if r.Changes, err = a.roomChanges(ctx, in); err != nil {
			return r, err
		}
		if r.Messages, err = a.Store.Messages(ctx, in.ID, 0, 1000); err != nil {
			return r, err
		}
		calls, err := a.Store.IncidentToolCalls(ctx, in.ID)
		if err != nil {
			return r, err
		}
		if err = a.approvalText(ctx, calls); err != nil {
			return r, err
		}
		r.ToolCalls = make([]RoomToolCall, len(calls))
		for i, call := range calls {
			r.ToolCalls[i] = roomCall(call)
		}
		if r.Questions, err = a.Store.IncidentQuestions(ctx, in.ID); err != nil {
			return r, err
		}
		if r.Runs, err = a.Store.Runs(ctx, in.ID); err != nil {
			return r, err
		}
		if r.Grants, err = a.Store.Grants(ctx, in.ID); err != nil {
			return r, err
		}
		if r.Suggestions, err = a.Tools.Suggestions(ctx, core.SuggestionQuery{IncidentID: in.ID}); err != nil {
			return r, err
		}
		r.Pages, err = a.Store.IncidentPages(ctx, in.ID)
		return r, err
	})
	handle(a, domain.RoleViewer, tagRoom, http.MethodGet, "/incidents/{id}/messages", "listMessages", "The conversation", func(ctx context.Context, in *afterInput) ([]domain.Message, error) {
		return a.Store.Messages(ctx, in.ID, in.After, in.Limit)
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/incidents/{id}/messages", "sendMessage", "Say something to the responder", func(ctx context.Context, in *ByIDSent[messageBody]) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Conversation.Send(ctx, domain.Message{IncidentID: in.ID, Direction: domain.ToAgent, Kind: domain.MessageHuman, AuthorID: u.ID, Body: in.Body.Body})
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/incidents/{id}/run", "startRun", "Put the responder on it", func(ctx context.Context, in *ByID) (*domain.Run, error) {
		return a.Conversation.Start(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodDelete, "/incidents/{id}/run", "stopRun", "Take the responder off it", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.Conversation.Stop(ctx, actor(ctx), in.ID, "stopped from the console")
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/questions/{id}/answer", "answerQuestion", "Answer the responder", func(ctx context.Context, in *ByIDSent[answerBody]) (None, error) {
		u, err := person(ctx)
		if err != nil {
			return None{}, err
		}
		return None{}, a.Conversation.Answer(ctx, u.ID, in.ID, in.Body.Answer)
	})
	handle(a, domain.RoleViewer, tagRoom, http.MethodGet, "/toolcalls/{id}", "getToolCall", "One tool call with its full redacted output", func(ctx context.Context, in *ByID) (domain.ToolCall, error) {
		call, err := a.Store.ToolCall(ctx, in.ID)
		if err != nil {
			return call, err
		}
		calls := []domain.ToolCall{call}
		err = a.approvalText(ctx, calls)
		return calls[0], err
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/toolcalls/{id}/decide", "decideToolCall", "Approve or reject an action", func(ctx context.Context, in *ByIDSent[decisionBody]) (*domain.ToolCall, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Tools.Decide(ctx, u.ID, in.ID, core.ApprovalDecision{Approve: in.Body.Approve, Comment: in.Body.Comment, Grant: in.Body.Grant})
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodDelete, "/grants/{id}", "deleteGrant", "Withdraw a standing approval", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.save(ctx, "grant.delete", "grant", func() string { return in.ID }, "", false, func(ctx context.Context) error { return a.Store.DeleteGrant(ctx, in.ID) })
	})
	// People run tools through the same policy and audit trail as the responder. Being
	// asked to approve your own action is skipped; being denied isn't.
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/incidents/{id}/tools/{tool}", "runTool", "Run a tool yourself", func(ctx context.Context, in *invokeInput) (*domain.ToolCall, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		out, err := a.Tools.Invoke(ctx, core.ToolCaller{Actor: domain.UserActor(u.ID), IncidentID: in.ID, Mode: domain.ModeAssist}, in.Tool, in.Body.Args)
		if err != nil {
			return nil, err
		}
		call, err := a.Store.ToolCall(ctx, out.CallID)
		return &call, err
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/incidents/{id}/page", "pageSomeone", "Page whoever is on call", func(ctx context.Context, in *ByIDSent[pageBody]) (*domain.Page, error) {
		return a.Pager.Page(ctx, actor(ctx), core.PageRequest{IncidentID: in.ID, Kind: domain.ReasonRequested, Text: in.Body.Text, Urgent: in.Body.Urgent})
	})
	handle(a, domain.RoleResponder, tagRoom, http.MethodPost, "/pages/{id}/ack", "ackPage", "Say you've got it", func(ctx context.Context, in *ByID) (*domain.Page, error) {
		u, err := person(ctx)
		if err != nil {
			return nil, err
		}
		return a.Pager.Ack(ctx, in.ID, u.ID, "console")
	})
}

func (a *API) waiting(ctx context.Context) (w Waiting, err error) {
	if w.Approvals, err = a.Store.ToolCallsByStatus(ctx, domain.CallPendingApproval); err != nil {
		return w, err
	}
	if err = a.approvalText(ctx, w.Approvals); err != nil {
		return w, err
	}
	if w.Questions, err = a.Store.OpenQuestions(ctx); err != nil {
		return w, err
	}
	if w.Suggestions, err = a.Tools.Suggestions(ctx, core.SuggestionQuery{Open: true}); err != nil {
		return w, err
	}
	w.Pages, err = a.Store.WaitingPagesWithDeliveries(ctx)
	return w, err
}

func (a *API) overview(ctx context.Context, _ *None) (o Overview, err error) {
	if p := auth.From(ctx); p != nil && p.Can(domain.RoleAdmin) {
		if a.ConfigProblem != nil {
			o.ConfigProblem = a.ConfigProblem()
		}
		o.GitHubProblem, err = a.githubProblem(ctx)
		if err != nil {
			return o, err
		}
		o.ProviderProblem, err = a.providerProblem(ctx)
		if err != nil {
			return o, err
		}
	}
	if o.Learned, err = a.Store.WeeklyExperience(ctx); err != nil {
		return o, err
	}
	if o.Components, err = a.Store.Components(ctx); err != nil {
		return o, err
	}
	o.Status = domain.StatusOperational
	for _, c := range o.Components {
		o.Status = domain.WorstStatus(o.Status, c.Status)
	}
	if o.Groups, err = a.Store.Groups(ctx); err != nil {
		return o, err
	}
	if o.Incidents, err = a.Store.Incidents(ctx, store.IncidentFilter{Open: true, Limit: math.MaxInt32}); err != nil {
		return o, err
	}
	if o.Recent, err = a.Store.Incidents(ctx, store.IncidentFilter{Resolved: true, ResolvedSince: a.Clock.Now().Add(-7 * 24 * time.Hour), Limit: 10}); err != nil {
		return o, err
	}
	if o.Maintenance, err = a.Store.Maintenances(ctx, math.MaxInt32, domain.MaintenanceActive, domain.MaintenanceScheduled); err != nil {
		return o, err
	}
	slices.Reverse(o.Maintenance) // what's under way first, then what's next
	o.Maintenance = o.Maintenance[:min(len(o.Maintenance), 20)]
	if o.LiveRuns, err = a.Store.LiveRuns(ctx); err != nil {
		return o, err
	}
	if o.Waiting, err = a.waiting(ctx); err != nil {
		return o, err
	}
	unmapped, err := a.Store.Checks(ctx, store.CheckFilter{Unmapped: true})
	if err != nil {
		return o, err
	}
	for _, check := range unmapped {
		if !check.Muted && check.EffectiveImpact() != domain.ImpactNone {
			o.Unmapped++
		}
	}
	if o.Unmapped > 0 {
		settings, err := a.Settings.Settings(ctx)
		if err != nil {
			return o, err
		}
		if settings.Correlation.Unmapped == "ignore" {
			o.Unmapped = 0
		}
	}
	o.Responder, err = a.Responder.Status(ctx)
	return o, err
}

func (a *API) approvalText(ctx context.Context, calls []domain.ToolCall) error {
	names := map[string]string{}
	for i := range calls {
		c := &calls[i]
		if c.Status != domain.CallPendingApproval {
			c.ShowRequest()
			continue
		}
		name := ""
		if c.RunnerID != nil {
			id := *c.RunnerID
			if _, ok := names[id]; !ok {
				r, err := a.Store.Runner(ctx, id)
				if err != nil {
					return err
				}
				names[id] = r.Name
			}
			name = names[id]
		}
		c.Action, c.Claim = c.ApprovalAction(name), c.ApprovalClaim()
		c.Words = redact.StoredText(words.Of(*c, name).Ask)
		tried, err := a.Store.Tried(ctx, *c)
		if err != nil {
			return err
		}
		if len(tried) > 0 {
			c.Action += "\n" + store.TriedBefore(tried)
		}
		c.ShowRequest()
	}
	return nil
}

func (a *API) roomChanges(ctx context.Context, in *ByID) ([]domain.RepositoryChange, error) {
	rows, err := a.Store.IncidentChanges(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	p := auth.From(ctx)
	out := make([]domain.RepositoryChange, 0, len(rows))
	for _, c := range rows {
		if p != nil && p.Token == nil && p.Can(domain.RoleAdmin) {
			var patch domain.ChangePatch
			if err = a.Box.OpenJSON(c.ID, c.PatchEnc, &patch); err != nil {
				return nil, err
			}
			c.Diff = patch.Diff
		}
		out = append(out, c.RepositoryChange)
	}
	return out, nil
}
