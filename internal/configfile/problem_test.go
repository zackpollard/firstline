package configfile

import (
	"context"
	"errors"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestProblemEvents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d := fixture(db, clk)
		f := newFolder(t, d)
		s := New(d)
		const good = "components: [{slug: web, name: Web}]"
		const bad = "components: [{slug: web}]"
		const other = "components: [{name: Web}]"
		for _, tc := range []struct {
			file    string
			problem bool
			events  int
		}{
			{good, false, 1}, {good, false, 0},
			{bad, true, 1}, {bad, true, 0}, {other, true, 1}, {other, true, 0},
			{good, false, 1}, {good, false, 0},
			{bad, true, 1}, {"components: [{slug: web, name: Online}]", false, 1},
		} {
			seq, err := db.LastEventSeq(ctx)
			must(t, err)
			s.Load(ctx, f.write(tc.file).dir)
			if (s.Problem() != "") != tc.problem {
				t.Fatalf("%q: %s", tc.file, s.Problem())
			}
			events, err := db.EventsAfter(ctx, seq, 20)
			must(t, err)
			count := 0
			for _, e := range events {
				if e.Type == core.EventSettingsChanged {
					if string(e.Data) != "{}" || e.IncidentID != "" || e.ObjectID != "" {
						t.Fatal("configuration details leaked", e)
					}
					count++
				}
			}
			if count != tc.events {
				t.Fatalf("%q: got %d settings events, want %d", tc.file, count, tc.events)
			}
		}
	})
}

type unavailablePublisher struct{}

func (unavailablePublisher) Publish(context.Context, string, string, string, any) error {
	return errors.New("event unavailable")
}

func TestProblemPublicationRetries(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		d := fixture(db, clk)
		f := newFolder(t, d).write("components: [{slug: web}]")
		s := New(d)
		s.Publisher = unavailablePublisher{}
		s.Load(ctx, f.dir)
		if s.Problem() == "" {
			t.Fatal("hidden problem")
		}
		s.Publisher = d.Publisher
		s.Load(ctx, f.dir)
		s.Load(ctx, f.dir)
		events, err := db.EventsAfter(ctx, 0, 10)
		must(t, err)
		if len(events) != 1 || events[0].Type != core.EventSettingsChanged {
			t.Fatal(events)
		}
	})
}
