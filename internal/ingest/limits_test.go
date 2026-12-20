package ingest

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func fillSource(exec storetest.Exec, source string, n int) {
	exec(`WITH RECURSIVE nums(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM nums WHERE i<?)
 INSERT INTO checks(id, source_id, external_key, name, state_since, last_seen_at, created_at)
 SELECT 'check_' || i, ?, 'key_' || i, 'Check ' || i, 0, 0, 0 FROM nums`, n, source)
}

func TestCheckLimit(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		ctx := t.Context()
		s := service(db, clk)
		var logs bytes.Buffer
		s.Log = slog.New(slog.NewTextHandler(&logs, nil))
		src, url, err := s.Create(ctx, domain.System, domain.SourceWebhook, "one", []byte(`{"arrayPath":"events"}`))
		must(t, err)
		fillSource(exec, src.ID, 4999)
		send := func(body string, want int) {
			t.Helper()
			w := httptest.NewRecorder()
			New(s.Deps).Handler().ServeHTTP(w, httptest.NewRequest("POST", url, strings.NewReader(`{"events":[`+body+`]}`)))
			if w.Code != want || want == 422 && !strings.Contains(w.Body.String(), "5,000") {
				t.Fatal(w.Code, w.Body)
			}
		}
		const extra = `{"key":"private","status":"down"}`
		send(`{"key":"last","status":"down"},`+extra+`,{"key":"last","status":"ok"}`, 202)
		send(extra, 422)
		send(extra, 422)
		send(extra+`,{"key":"key_1","status":"down"}`, 202)
		send("", 202)
		count, err := db.SourceCheckCount(ctx, src.ID)
		must(t, err)
		if count != 5000 {
			t.Fatal(count)
		}
		if _, err := db.CheckByKey(ctx, src.ID, "private"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		if alerts, err := db.Alerts(ctx, 10); err != nil || len(alerts) != 3 {
			t.Fatal(alerts, err)
		}
		for key, want := range map[string]domain.CheckState{"key_1": domain.CheckFiring, "last": domain.CheckOK} {
			c, err := db.CheckByKey(ctx, src.ID, key)
			must(t, err)
			if c.State != want {
				t.Fatal(c)
			}
		}
		if strings.Count(logs.String(), "5,000") != 1 || strings.Contains(logs.String(), "private") {
			t.Fatal(logs.String())
		}
		status := func(want string) {
			t.Helper()
			list, err := db.SourcesWithStatus(ctx)
			must(t, err)
			if list[0].LastError != want {
				t.Fatal(list)
			}
		}
		status(checkLimitMessage)
		other, _, err := s.Create(ctx, domain.System, domain.SourceWebhook, "two", nil)
		must(t, err)
		must(t, s.Record(ctx, other.ID, "", []domain.Signal{{ExternalKey: "private", State: domain.CheckOK}}))
		if count, err := db.SourceCheckCount(ctx, other.ID); err != nil || count != 1 {
			t.Fatal(count, err)
		}
		must(t, db.DeleteCheck(ctx, "check_1"))
		send(extra, 202)
		status("")
	})
}

func TestConcurrentIntakeSharesTheLastPlace(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		ctx := t.Context()
		s := service(db, clk)
		src, url, err := s.Create(ctx, domain.System, domain.SourceWebhook, "one", nil)
		must(t, err)
		fillSource(exec, src.ID, 4999)
		replies := make(chan int, 2)
		for i := range 2 {
			go func() {
				w := httptest.NewRecorder()
				service(db, clk).Handler().ServeHTTP(w, httptest.NewRequest("POST", url, strings.NewReader(fmt.Sprintf(`{"key":"new%d","status":"down"}`, i))))
				replies <- w.Code
			}()
		}
		a, b := <-replies, <-replies
		if min(a, b) != 202 || max(a, b) != 422 {
			t.Fatal(a, b)
		}
		if count, err := db.SourceCheckCount(ctx, src.ID); err != nil || count != 5000 {
			t.Fatal(count, err)
		}
	})
}

// A full source that names every alert afresh is still being heard, and stops dropping
// alerts as soon as there's room.
func TestAFullSourceIsNotSilent(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		ctx := t.Context()
		src, url, err := service(db, clk).Create(ctx, domain.System, domain.SourceWebhook, "one", nil)
		must(t, err)
		fillSource(exec, src.ID, 5000)
		clk.Advance(time.Hour)
		w := httptest.NewRecorder()
		service(db, clk).Handler().ServeHTTP(w, httptest.NewRequest("POST", url, strings.NewReader(`{"key":"new","status":"down"}`)))
		list, err := db.SourcesWithStatus(ctx)
		must(t, err)
		if w.Code != 422 || list[0].LastError != checkLimitMessage || list[0].LastSeenAt == nil || !list[0].LastSeenAt.Equal(clk.Now()) {
			t.Fatal(w.Code, list)
		}
		must(t, db.DeleteCheck(ctx, "check_1"))
		list, err = db.SourcesWithStatus(ctx)
		must(t, err)
		if list[0].LastError != "" {
			t.Fatal("it still says alerts are being dropped:", list)
		}
	})
}
