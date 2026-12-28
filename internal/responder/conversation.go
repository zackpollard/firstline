package responder

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Send queues a message for the responder of an incident. Without a live run it
// waits for the next one.
func (s *Service) Send(ctx context.Context, msg domain.Message) error {
	msg.Body = clean(msg.Body)
	if strings.TrimSpace(msg.Body) == "" {
		return domain.Invalid("body", "is empty")
	}
	msg.Direction, msg.DeliveredAt = domain.ToAgent, nil
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		inc, err := s.d.Store.IncidentForChange(ctx, msg.IncidentID)
		if err != nil {
			return err // the message refers to the run, which comes after the incident
		}
		if err := inc.CheckMerged(); err != nil {
			return err
		}
		run, err := s.d.Store.LiveRun(ctx, msg.IncidentID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		msg.RunID = nil
		if err == nil {
			msg.RunID = &run.ID
		}
		if err := s.d.Store.InsertMessage(ctx, &msg); err != nil {
			return err
		}
		if msg.Kind == domain.MessageHuman {
			// Paging also reads the timeline to tell whether whoever acknowledged is still around.
			entry := core.TimelineNote{Kind: domain.TimelineMessage, Title: "Message to the responder", Body: msg.Body, Data: map[string]any{"messageId": msg.ID}}
			if _, err := s.d.Incidents.Note(ctx, author(msg.AuthorID), msg.IncidentID, entry); err != nil {
				return err
			}
		}
		return s.d.Publisher.Publish(ctx, core.EventMessage, msg.IncidentID, msg.ID, nil)
	})
}

func author(id string) domain.Actor {
	switch {
	case id == "":
		return domain.System
	case strings.HasPrefix(id, "usr_"):
		return domain.UserActor(id)
	default:
		return domain.Actor{Kind: domain.ActorToken, ID: id}
	}
}

// Answer closes a question and tells the responder.
func (s *Service) Answer(ctx context.Context, userID, questionID, answer string) error {
	answer = clean(answer)
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		q, err := s.d.Store.Question(ctx, questionID)
		if err != nil {
			return err
		}
		if err := s.d.Store.LockIncident(ctx, q.IncidentID); err != nil {
			return err
		}
		if err := s.d.Store.AnswerQuestion(ctx, questionID, answer, userID); err != nil {
			return err
		}
		if err := s.Send(ctx, domain.Message{IncidentID: q.IncidentID, Kind: domain.MessageAnswer, AuthorID: userID, Body: answer, RefID: q.ID}); err != nil {
			return err
		}
		entry := core.TimelineNote{Kind: domain.TimelineAnswer, Title: "Answered the responder's question", Body: answer, Data: map[string]any{"questionId": q.ID, "about": q.CreatedAt}}
		if answer == domain.PracticeRun && slices.Contains(q.Options, answer) {
			entry.Data["practice"] = true
		}
		if _, err := s.d.Incidents.Note(ctx, domain.UserActor(userID), q.IncidentID, entry); err != nil {
			return err
		}
		return s.d.Publisher.Publish(ctx, core.EventQuestionChanged, q.IncidentID, q.ID, nil)
	})
}

// Start puts the responder on an incident by hand.
func (s *Service) Start(ctx context.Context, by domain.Actor, incidentID string) (*domain.Run, error) {
	set, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if !set.Responder.Enabled {
		return nil, domain.Invalid("", "The responder is turned off in the settings.")
	}
	if problem := s.problem(ctx, set.Responder.Engine); problem != "" {
		return nil, domain.Invalid("", "The responder can't start: %s", problem)
	}
	var run *domain.Run
	err = s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.d.Store.LockIncident(ctx, incidentID); err != nil {
			return err
		}
		inc, err := s.d.Store.Incident(ctx, incidentID)
		if err != nil {
			return err
		}
		if err := inc.CheckMerged(); err != nil {
			return err
		}
		if !inc.Status.Open() {
			return domain.Conflict("The incident is resolved. Reopen it before starting the responder.")
		}
		if _, err := s.d.Store.LiveRun(ctx, incidentID); err == nil {
			return domain.Conflict("The responder is already working on this incident.")
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		run, err = s.open(ctx, by, set, inc)
		return err
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

// open creates a queued run. The tick gives it its first turn.
func (s *Service) open(ctx context.Context, by domain.Actor, set domain.Settings, inc domain.Incident) (*domain.Run, error) {
	run := &domain.Run{
		IncidentID: inc.ID, Engine: set.Responder.Engine, Model: set.Responder.Model,
		Mode: effectiveMode(set, inc), Status: domain.RunQueued, SessionID: uuid.NewString(),
		// Another replica's clock may be ahead of ours, and a run from before this opening is over.
		CreatedAt: inc.ActiveSince,
	}
	if err := s.d.Store.CreateRun(ctx, run); err != nil {
		return nil, err
	}
	if err := s.note(ctx, by, inc.ID, "The responder was put on the incident", ""); err != nil {
		return nil, err
	}
	return run, s.runChanged(ctx, *run)
}

// effectiveMode is the mode tool calls are judged by right now.
func effectiveMode(set domain.Settings, inc domain.Incident) domain.Mode {
	if inc.OwnerKind == domain.OwnerUser {
		return domain.ModeObserve
	}
	return set.Responder.Mode
}

// Stop takes the responder off an incident.
func (s *Service) Stop(ctx context.Context, by domain.Actor, incidentID, reason string) error {
	runID := ""
	for attempt := 0; ; attempt++ {
		run, err := s.d.Store.LiveRun(ctx, incidentID)
		if attempt > 0 && (errors.Is(err, domain.ErrNotFound) || err == nil && run.ID != runID) {
			return nil // it ended, and whoever started another wants that one
		}
		if err != nil {
			return err
		}
		runID = run.ID
		err = s.end(ctx, run, ending{to: domain.RunStopped, by: by, title: "The responder was stopped", why: reason})
		// The tick may have moved the run since it was read. A person's decision still stands.
		if !errors.Is(err, domain.ErrConflict) || attempt == 4 {
			return err
		}
	}
}

// clean drops what Postgres can't store in text.
func clean(text string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "")
}
