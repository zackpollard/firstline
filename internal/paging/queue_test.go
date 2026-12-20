package paging

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestAutoPageQueueDeadline(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.i.Severity, f.i.Automatic = domain.SeverityMajor, true
		must(t, f.db.CreateIncident(f.ctx, &f.i))
		cfg := domain.DefaultSettings().Responder
		cfg.Enabled = true
		must(t, f.db.PutSetting(f.ctx, "responder", cfg, false))
		f.email(f.u)
		f.clk.Advance(3 * time.Minute)
		run := domain.Run{IncidentID: f.i.ID, Status: domain.RunQueued}
		must(t, f.db.CreateRun(f.ctx, &run))
		due := run.CreatedAt.Add(5 * time.Minute)
		f.clk.Set(due.Add(-time.Millisecond))
		if next := f.tick(); !next.Equal(due) || f.out.count() != 0 {
			t.Errorf("next tick %v, want %v, sends %d", next, due, f.out.count())
		}
		f.clk.Set(due)
		for range 2 {
			f.restart()
			f.tick()
		}
		still, err := f.db.LiveRun(f.ctx, f.i.ID)
		must(t, err)
		if still.ID != run.ID || still.Status != domain.RunQueued || still.StartedAt != nil || !still.CreatedAt.Equal(run.CreatedAt) {
			t.Fatal(still)
		}
		p := f.latest()
		if len(p.Reasons) != 1 || p.Reasons[0].Kind != domain.ReasonSeverity || p.Reasons[0].Severity != domain.SeverityMajor || f.out.count() != 1 {
			t.Fatal(p)
		}
	})
}

func TestQueueDeadlineExceptions(t *testing.T) {
	for _, tc := range []struct {
		threshold string
		retry     bool
	}{
		{"never", false}, {"critical", false}, {"auto", true},
	} {
		t.Run(tc.threshold, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.i.Severity = domain.SeverityMajor
				must(t, f.db.UpdateIncident(f.ctx, &f.i))
				cfg := domain.DefaultSettings().Paging
				cfg.OnOpenSeverity = tc.threshold
				must(t, f.db.PutSetting(f.ctx, "paging", cfg, false))
				run := domain.Run{IncidentID: f.i.ID, Status: domain.RunQueued}
				must(t, f.db.CreateRun(f.ctx, &run))
				if tc.retry {
					must(t, f.db.ClaimRun(f.ctx, run, "token"))
					run.Status = domain.RunWorking
					must(t, f.db.RetryTurn(f.ctx, run, "", "interrupted", f.clk.Now().Add(time.Minute)))
				}
				f.clk.Advance(10 * time.Minute)
				f.restart()
				f.tick()
				pages, err := f.db.IncidentPages(f.ctx, f.i.ID)
				must(t, err)
				if len(pages) != 0 {
					t.Fatal(pages)
				}
			})
		})
	}
}
