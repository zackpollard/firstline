package api

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// listener records how long the server is willing to wait for the client to read.
type listener struct {
	http.ResponseWriter
	until time.Time
}

func (l *listener) Unwrap() http.ResponseWriter { return l.ResponseWriter }
func (l *listener) SetWriteDeadline(t time.Time) error {
	l.until = t
	return nil
}

func TestStream(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		log := slog.New(slog.DiscardHandler)
		s := &Surface{Log: log, Store: db, Subscriber: bus.New(db, log)}
		waits := make(chan time.Time, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			l := &listener{ResponseWriter: w}
			defer func() { waits <- l.until }()
			s.stream(l, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{User: &domain.User{Role: domain.RoleViewer}})))
		}))
		defer srv.Close()
		say := func(what string) {
			if err := db.AppendEvent(t.Context(), domain.Event{Type: what}); err != nil {
				t.Fatal(err)
			}
		}
		// connect reads what the server sends at once, and returns the ID a browser would remember.
		connect := func(last string) (id, said string) {
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if last != "" {
				r.Header.Set("Last-Event-ID", last)
			}
			resp, err := srv.Client().Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			lines, ready := bufio.NewScanner(resp.Body), false
			for lines.Scan() {
				line := lines.Text()
				said += line + "\n"
				if v, ok := strings.CutPrefix(line, "id: "); ok {
					id = v
				}
				if ready = ready || line == ": ready"; ready && line == "" {
					break
				}
			}
			return id, said
		}
		say("incident.opened")
		id, said := connect("")
		if strings.Contains(said, "incident.opened") {
			t.Fatal("a first visit gets old news")
		}
		// Nothing happened before the connection ended, and something did before the next.
		say("incident.resolved")
		if _, said = connect(id); !strings.Contains(said, "incident.resolved") || strings.Contains(said, "incident.opened") {
			t.Errorf("after %q it missed what happened in between: %s", id, said)
		}
		if until := <-waits; until.IsZero() || time.Until(until) > streamLife+streamPing {
			t.Errorf("waits for a client that doesn't read until %v", until)
		}
	})
}
