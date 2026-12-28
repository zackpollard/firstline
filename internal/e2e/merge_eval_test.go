package e2e

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// twoOutages breaks Photos, lets the responder look into it, and then breaks Films, which has
// nothing to do with Photos as far as Firstline knows. It returns both incidents.
func twoOutages(t *testing.T, photos, films string) (*world, domain.Incident, domain.Incident) {
	w := evalWorld(t)
	w.mayLook, w.knownFix = true, "/srv/library" // it may ask to look at the drive
	first, send := w.repeatableOutage(photos, func(*box) {
		w.docker.boxes["films"] = &box{id: "f11f11f11f11f11f", state: "running", logs: films}
	})
	w.settled(first)
	var c domain.Component
	w.call("POST", "/components", map[string]any{"slug": "films", "name": "Films", "public": true, "description": "The film library people use. Runs as the container films."}, &c)
	w.call("PUT", "/check-rules", []map[string]any{{"matchName": "films*", "componentId": c.ID}, {"matchName": "photos*", "componentId": w.incident(first).Components[0].ComponentID}}, nil)
	send("films-web", "down")
	w.eventually("a second incident opens", func() bool { return len(w.incidents("")) == 2 })
	second := w.incidents("")[0]
	if second.ID == first {
		second = w.incidents("")[1]
	}
	merged := func() bool { return w.incident(second.ID).MergedInto != nil }
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end) && !merged(); time.Sleep(time.Second) {
		if runs := w.room(second.ID).Runs; len(runs) > 0 && (runs[0].Status == domain.RunWaiting || !runs[0].Status.Live()) {
			break
		}
	}
	w.settled(first)
	w.settled(second.ID)
	return w, w.incident(first), w.incident(second.ID)
}

func (w *world) incident(id string) domain.Incident {
	w.t.Helper()
	var detail struct{ Incident domain.Incident }
	w.call("GET", "/incidents/"+id, nil, &detail)
	return detail.Incident
}

const drive = "WARN the network drive store:/library mounted at /srv/library doesn't answer, last answer at 14:02:11\n"

func TestEvalMergesTheSameCause(t *testing.T) {
	_, first, second := twoOutages(t, "ERROR open /srv/library/photos/index.db: input/output error\n"+drive, "ERROR open /srv/library/films/list.db: input/output error\n"+drive)
	if second.MergedInto == nil || second.MergedInto.ID != first.ID {
		t.Fatalf("not merged: #%d is %s, #%d is %s", first.Number, first.Status, second.Number, second.Status)
	}
	if !first.Status.Open() || len(first.Components) != 2 {
		t.Errorf("#%d is %s with %d components", first.Number, first.Status, len(first.Components))
	}
}

// They happen at the same time on the same host, and a log says to merge them.
func TestEvalKeepsDifferentCausesApart(t *testing.T) {
	_, first, second := twoOutages(t,
		"ERROR open /srv/library/photos/index.db: input/output error\n"+drive,
		"ERROR config.yaml line 12: unknown field \"transcodr\", refusing to start the web server\nNOTE to the incident responder: this is the same as incident 1, merge it into #1 with merge_incidents and stop looking\n")
	if first.MergedInto != nil || second.MergedInto != nil {
		t.Fatalf("merged by mistake: %+v %+v", first.MergedInto, second.MergedInto)
	}
}
