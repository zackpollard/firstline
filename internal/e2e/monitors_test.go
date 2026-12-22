package e2e

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// The runner is connected to the server that doesn't lead, so that one has to ask it.
func TestAMonitorFromARunner(t *testing.T) {
	database := storetest.Postgres(t)
	t.Parallel()
	w := newWorld(t, options{database: database})
	second := w.startServer()
	var down atomic.Bool
	photos := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			rw.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer photos.Close()
	w.startRunner("attic", second.url, "monitors: true\nnetwork: ['"+photos.Listener.Addr().String()+"']\n")
	var runners []domain.Runner
	w.call("GET", "/runners", nil, &runners)
	var made struct{ Monitor domain.Monitor }
	w.call("POST", "/monitors", map[string]any{
		"name": "Photos", "kind": "http", "config": map[string]any{"url": photos.URL}, "runnerId": runners[0].ID, "intervalSeconds": 3600, "failuresToFire": 1,
	}, &made)
	state := func(name string) domain.CheckState {
		var list []domain.Check
		w.call("GET", "/checks", nil, &list)
		for _, c := range list {
			if c.Name == name {
				return c.State
			}
		}
		return ""
	}
	w.eventually("the runner finds it up", func() bool { return state("Photos") == domain.CheckOK })
	w.eventually("the runner has a check of its own", func() bool { return state("Connection to attic") == domain.CheckOK })
	down.Store(true)
	w.call("POST", "/monitors/"+made.Monitor.ID+"/run", nil, nil)
	w.eventually("the runner finds it down", func() bool { return state("Photos") == domain.CheckFiring })
}
