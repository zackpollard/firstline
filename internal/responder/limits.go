package responder

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func limitsLine(set domain.ResponderSettings, run domain.Run, active time.Duration) string {
	minutes := int(math.Ceil((time.Duration(set.MaxMinutes)*time.Minute - active).Minutes()))
	line := "Left in this run: " + count(max(0, set.MaxActions-run.Actions), "action") + ", " + count(max(0, minutes), "minute") + " of work"
	if set.MaxCostUSD > 0 {
		line += fmt.Sprintf(", $%.2f", max(0, set.MaxCostUSD-run.CostUSD))
	}
	return line + "."
}

func (s *Service) remindLimits(ctx context.Context, set domain.ResponderSettings, run domain.Run, t *turn, w *wake) error {
	active := time.Duration(run.ActiveMS) * time.Millisecond
	now := s.d.Clock.Now()
	if t != nil {
		active += t.used.running(now)
	}
	half := time.Duration(set.MaxMinutes) * time.Minute / 2
	halfActions := set.MaxActions > 0 && 2*run.Actions >= set.MaxActions
	halfCost := set.MaxCostUSD > 0 && 2*run.CostUSD >= set.MaxCostUSD
	if active < half && !halfActions && !halfCost {
		if t != nil {
			w.at(now.Add(half - active))
		}
		return nil
	}
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		first, err := s.d.Store.MarkLimitsReminded(ctx, run.ID)
		if err != nil || !first {
			return err
		}
		return s.tell(ctx, domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Kind: domain.MessageNote, RefID: "limits", Body: limitsLine(set, run, active)})
	})
}
