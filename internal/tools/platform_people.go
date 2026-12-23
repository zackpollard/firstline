package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// settleTime is how long a change gets to show its effect before a question about it pages somebody.
const settleTime = 2 * time.Minute

const nobodyYet = " Nobody is in working hours, so they'll hear about it when their hours start. If it can't wait, page_human with urgent set."

// peopleTools reach people, or the responder itself later on.
func (s *Service) peopleTools() []platformTool {
	return []platformTool{
		whileOpen("ask_human",
			"Ask the people on call a question you need answered to go on, such as a decision or something only they know. After recovery this waits quietly, even when marked urgent. Use page_human for urgent risks. Otherwise it pages, up to two minutes later if you just changed something or a check just recovered, and the answer arrives as a message. Ask one thing at a time, with what you found and what you recommend. For approval of an action, just call the action: it asks by itself.",
			`{"type":"object","properties":{"question":{"type":"string","minLength":1,"maxLength":2000},"options":{"type":"array","maxItems":6,"items":{"type":"string","minLength":1,"maxLength":200},"description":"Suggested answers. They can always write their own."},"urgent":{"type":"boolean","description":"Wake people outside their working hours. Only when waiting until morning would make things worse."},"urgent_reason":{"type":"string","minLength":1,"maxLength":500,"description":"Why it can't wait. Required when urgent is true."}},"required":["question"],"additionalProperties":false}`,
			s.askHuman),
		whileOpen("page_human",
			"Page whoever is on call because a person is needed here: you're stuck, it's getting worse, or it needs hands you don't have. Put your findings in the summary first, so they can pick it up.",
			`{"type":"object","properties":{"reason":{"type":"string","minLength":1,"maxLength":1000,"description":"Why a person is needed, in a sentence or two. They read this on their phone."},"urgent":{"type":"boolean","description":"Wake people outside their working hours. Say in the reason why it can't wait."}},"required":["reason"],"additionalProperties":false}`,
			s.pageHuman),
		whileOpen("schedule_followup",
			"Get a message from yourself later, such as to check that a fix held. Nothing runs in between, so prefer this to waiting.",
			`{"type":"object","properties":{"minutes":{"type":"integer","minimum":1,"maximum":1440},"note":{"type":"string","minLength":1,"maxLength":1000,"description":"What to check, and what you expect to see."}},"required":["minutes","note"],"additionalProperties":false}`,
			s.scheduleFollowup),
	}
}

type askArgs struct {
	Question     string   `json:"question"`
	Options      []string `json:"options"`
	Urgent       bool     `json:"urgent"`
	UrgentReason string   `json:"urgent_reason"`
}

func (s *Service) askHuman(ctx context.Context, c platformCall, a askArgs) (answer, error) {
	why := plainText(a.UrgentReason)
	if a.Urgent && why == "" {
		return answer{}, domain.Invalid("urgent_reason", "is required when urgent is true")
	}
	q := domain.Question{
		IncidentID: c.incident.ID, RunID: c.call.RunID, Body: plainText(a.Question), Options: make([]string, len(a.Options)),
		// Another replica's clock may be ahead, and a question from before this opening is withdrawn.
		CreatedAt: c.incident.ActiveSince,
	}
	for i, o := range a.Options {
		q.Options[i] = plainText(o)
	}
	if err := s.Store.InsertQuestion(ctx, &q); err != nil {
		return answer{}, err
	}
	if err := s.Publisher.Publish(ctx, core.EventQuestionChanged, c.incident.ID, q.ID, map[string]string{"status": string(q.Status)}); err != nil {
		return answer{}, err
	}
	body, text := q.Body, q.Body
	if len(q.Options) > 0 {
		body += "\nOptions: " + strings.Join(q.Options, "; ")
	}
	if a.Urgent {
		body += "\nMarked urgent: " + why
		text += "\nWhy it can't wait: " + why
	}
	if _, err := s.Incidents.Note(ctx, c.call.Actor, c.incident.ID, core.TimelineNote{
		Kind: domain.TimelineQuestion, Title: "Asked a question", Body: body, Data: map[string]any{"questionId": q.ID, "toolCallId": c.call.ID},
	}); err != nil {
		return answer{}, err
	}
	recovered, err := s.Store.ChecksRecovered(ctx, c.incident.ID)
	if err != nil {
		return answer{}, err
	}
	if recovered {
		if err = s.Store.QuietQuestion(ctx, q.ID); err != nil {
			return answer{}, err
		}
		return confirm("Checks recovered. The question is waiting without a page. Use page_human for urgent risks.")
	}
	req := core.PageRequest{IncidentID: c.incident.ID, Kind: domain.ReasonQuestion, Text: text, RefID: q.ID, Urgent: a.Urgent}
	if !a.Urgent {
		changed, err := s.Store.LastChange(ctx, c.incident.ID)
		if err != nil {
			return answer{}, err
		}
		if changed != nil { // another replica's clock may be ahead
			if now := s.Clock.Now(); now.Before(*changed) {
				changed = &now
			}
			req.NotBefore = changed.Add(settleTime)
		}
	}
	page, err := s.Pager.Page(ctx, c.call.Actor, req)
	if err != nil {
		return answer{}, err
	}
	done := "The question is asked. The answer will arrive as a message, so carry on with what you can or end your turn."
	if c.call.RunID == nil {
		done = "The question is asked. get_incident shows the answer."
	}
	switch {
	case isHeld(page):
		done += nobodyYet
	case page == nil:
		done += " Something changed just now, so nobody is paged for up to two minutes. If every check has recovered by then, it waits without a page. Otherwise people hear about it then, or when their hours start. If it can't wait, page_human with urgent set."
	}
	return confirm("%s", done)
}

type pageArgs struct {
	Reason string `json:"reason"`
	Urgent bool   `json:"urgent"`
}

func (s *Service) pageHuman(ctx context.Context, c platformCall, a pageArgs) (answer, error) {
	page, err := s.Pager.Page(ctx, c.call.Actor, core.PageRequest{IncidentID: c.incident.ID, Kind: domain.ReasonRequested, Text: plainText(a.Reason), RefID: c.call.ID, Urgent: a.Urgent})
	if err != nil {
		return answer{}, err
	}
	if isHeld(page) {
		return confirm("The page is waiting.%s", nobodyYet)
	}
	if c.call.RunID == nil {
		return confirm("People are being paged. get_incident shows when someone acknowledges.")
	}
	return confirm("People are being paged. You'll get a message when someone acknowledges.")
}

type followupArgs struct {
	Minutes int64  `json:"minutes"`
	Note    string `json:"note"`
}

func (s *Service) scheduleFollowup(ctx context.Context, c platformCall, a followupArgs) (answer, error) {
	_, err := s.Store.LiveRun(ctx, c.incident.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return answer{}, domain.Invalid("", "The responder isn't working on incident %d, so nobody would get the follow-up.", c.incident.Number)
	}
	if err != nil {
		return answer{}, err
	}
	err = s.Conversation.Send(ctx, domain.Message{
		IncidentID: c.incident.ID, Direction: domain.ToAgent, Kind: domain.MessageFollowup, RefID: c.call.ID,
		Body:         "This is the follow-up that was scheduled, with the note left for it.\n" + redact.Untrusted("follow-up note", plainText(a.Note)),
		DeliverAfter: s.Clock.Now().Add(time.Duration(a.Minutes) * time.Minute),
	})
	if err != nil {
		return answer{}, err
	}
	return confirm("The responder will get the follow-up as a message in %d minutes.", a.Minutes)
}

func fixText(a fixArgs) string {
	var b strings.Builder
	for i, step := range a.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, plainText(step))
	}
	if risk := plainText(a.Risk); risk != "" {
		b.WriteString("\nRisk: " + risk)
	}
	return strings.TrimSpace(b.String())
}
