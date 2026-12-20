package monitor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func heartbeatDeadline(m domain.Monitor, from time.Time) time.Time {
	return from.Add(interval(m) + time.Duration(m.Config.HeartbeatGrace)*time.Second)
}

// headStart is how long an overdue heartbeat waits once this replica leads. Pings may have
// been lost while nobody could take them, so leave time for the next one, within reason.
func headStart(m domain.Monitor) time.Duration {
	return min(interval(m), 5*time.Minute) + time.Duration(m.Config.HeartbeatGrace)*time.Second
}

func overdue(m domain.Monitor) error {
	if m.LastOKAt == nil {
		return errors.New("the job has never reported success")
	}
	return fmt.Errorf("no successful ping since %s", m.LastOKAt.Format("2006-01-02 15:04 MST"))
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/hb/{token}", s.ping)
	mux.HandleFunc("/hb/{token}/{action}", s.ping)
	return mux
}

func (s *Service) ping(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action != "" && action != "start" && action != "fail" {
		http.NotFound(w, r)
		return
	}
	err := s.Store.Tx(r.Context(), func(ctx context.Context) error {
		m, err := s.Store.HeartbeatByHash(ctx, id.Hash(r.PathValue("token")))
		if err != nil {
			return err
		}
		now := s.Clock.Now()
		before := m.NextRunAt
		m.NextRunAt = heartbeatDeadline(m, now)
		if action == "start" {
			// The first start arms the deadline. Later ones leave it alone: a job that
			// starts every time and never finishes has to be missed.
			if m.LastRunAt != nil {
				return nil
			}
			m.LastRunAt = &now
			_, err := s.Store.FinishMonitor(ctx, m, before)
			return err
		}
		var problem error
		if action == "fail" {
			problem = errors.New("job reported a failure")
		}
		return s.finish(ctx, &m, before, now, problem)
	})
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.Log.Error("Could not record heartbeat", "error", err)
		http.Error(w, "Could not record the heartbeat", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// A missed ping has no external effect. Claim and observation commit together.
func (s *Service) missed(ctx context.Context, m domain.Monitor, now time.Time) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		next := now.Add(interval(m))
		ok, err := s.Store.ClaimMonitor(ctx, m, next)
		if err != nil || !ok {
			return err
		}
		m.NextRunAt = next
		return s.finish(ctx, &m, next, now, overdue(m))
	})
}
