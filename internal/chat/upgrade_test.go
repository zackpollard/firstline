package chat

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Somebody can upgrade from 0.8.0 while a page waits for an answer. Its button still counts, its
// text stays, and the chat takes over from there. A group isn't linked yet then, so anybody in it can
// still acknowledge, and the rest waits for the link.
func TestAPageFromBeforeTheUpgrade(t *testing.T) {
	t.Run("private", func(t *testing.T) { upgraded(t, "12", "12") })
	t.Run("group", func(t *testing.T) { upgraded(t, "", "55") })
}

func upgraded(t *testing.T, account, by string) {
	at := storetest.Start.Add(-5 * time.Minute)
	const body = `A person is needed to help with this incident.
• Waiting for approval: docker_restart on web-1 (operate)
container: "photos"`
	storetest.Upgraded(t, 7, strings.ReplaceAll(fmt.Sprintf(`
 INSERT INTO users(id,email,name,role,created_at,updated_at) VALUES('usr_1','oncall@example.invalid','On call','admin',NOW,NOW);
 INSERT INTO channels(id,user_id,kind,name,config_enc,created_at,updated_at) VALUES('chn_1','usr_1','telegram','Phone','config',NOW,NOW);
 INSERT INTO runners(id,name,public_key,created_at) VALUES('rnr_1','web-1','key',NOW);
 INSERT INTO incidents(id,number,title,status,severity,opened_at,active_since,updated_at) VALUES('inc_1',1,'Photos is down','investigating','major',NOW,NOW,NOW);
 INSERT INTO tool_calls(id,incident_id,actor_kind,tool,class,args,runner_id,decision,decision_why,status,ran,requested_at) VALUES('tcl_1','inc_1','agent','docker_restart','operate','{"container":"photos"}','rnr_1','ask','Restarts need a person.','pending_approval','no',NOW);
 INSERT INTO questions(id,incident_id,body,status,quiet,created_at) VALUES('qst_1','inc_1','Is the disk new?','open',TRUE,NOW);
 INSERT INTO pages(id,incident_id,urgency,status,title,body,reasons,created_at,updated_at) VALUES('pag_1','inc_1','urgent','active','Photos is down','%s','[{"kind":"approval","text":"docker_restart on web-1 (operate)\ncontainer: \"photos\"","refId":"tcl_1","at":"%s"}]',NOW,NOW);
 INSERT INTO page_deliveries(id,page_id,user_id,channel_id,channel_kind,step,round,status,attempts,provider_ref,ack_hash,created_at,sent_at) VALUES('dlv_1','pag_1','usr_1','chn_1','telegram',0,0,'sent',1,'77','%s',NOW,NOW);`,
		body, at.Format(time.RFC3339), id.Hash("old button")), "NOW", fmt.Sprint(at.UnixMilli())), func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ch, err := db.Channel(t.Context(), "chn_1")
		check(t, err)
		app := &recorder{full: true}
		r := room{ch, app, id.Hash(ch.ConfigEnc), "12", account, "Example", account, nil}
		s := &Service{DB: db, Clock: clk, Log: slog.Default(), Ready: func(context.Context) bool { return true }}
		pager(t, s, db, clk)
		check(t, s.syncRoom(t.Context(), r))
		if n := len(app.sent()); n != 0 {
			t.Fatal("it went out before there were rooms, so there's nothing to follow yet", app.sent())
		}
		page, err := s.Paging.Page(t.Context(), domain.System, core.PageRequest{IncidentID: "inc_1", Kind: domain.ReasonRequested, Text: "Uploads fail too."})
		check(t, err)
		if page.ID != "pag_1" || page.Body != body+"\n• Uploads fail too." {
			t.Fatal(page.ID, page.Body)
		}
		take(t, s, []room{r}, press(1, 77, "old button", by))
		if p, err := db.PageState(t.Context(), "pag_1"); err != nil || p.Status != domain.PageAcked || app.said() != "Acknowledged by On call" {
			t.Fatal("the old button doesn't count", p.Status, app.said(), err)
		}
		for range 2 {
			check(t, s.syncRoom(t.Context(), r))
		}
		kinds := map[string]post{}
		for _, p := range app.sent() {
			kinds[p.Kind] = p
		}
		if p := kinds["ack"]; p.Message != "77" || !strings.HasPrefix(p.Text, body) || p.Buttons[0].Label != "Acknowledged by On call" {
			t.Error("its message still asks", p)
		}
		if p := kinds["approval"]; p.Title != "Restart photos on web-1?" || (pressed(p, "Approve") == "") != (account == "") {
			t.Error("the action can't be approved", p)
		}
		if p := kinds["question"]; pressed(p, "Answer") == "" {
			t.Error("the question can't be answered", p)
		}
	})
}

// Somebody upgrades from 0.12.1 while Telegram shows an incident. It goes on with the messages that
// are there, from the same place in its queue.
func TestAnIncidentFromBeforeTheUpgrade(t *testing.T) {
	rev := id.Hash("config")
	storetest.Upgraded(t, 11, strings.ReplaceAll(fmt.Sprintf(`
 INSERT INTO users(id,email,name,role,created_at,updated_at) VALUES('usr_1','oncall@example.invalid','On call','admin',NOW,NOW);
 INSERT INTO channels(id,user_id,kind,name,config_enc,created_at,updated_at) VALUES('chn_1','usr_1','telegram','Phone','config',NOW,NOW);
 INSERT INTO incidents(id,number,title,status,severity,opened_at,active_since,updated_at) VALUES('inc_1',1,'Photos is down','investigating','major',NOW,NOW,NOW);
 INSERT INTO questions(id,incident_id,body,status,quiet,created_at) VALUES('qst_1','inc_1','Is the disk new?','open',FALSE,NOW);
 INSERT INTO pages(id,incident_id,urgency,status,title,body,reasons,created_at,updated_at) VALUES('pag_1','inc_1','urgent','active','Photos is down','Look.','[]',NOW,NOW);
 INSERT INTO page_deliveries(id,page_id,user_id,channel_id,channel_kind,step,round,status,attempts,provider_ref,ack_hash,created_at,sent_at) VALUES('dlv_1','pag_1','usr_1','chn_1','telegram',0,0,'sent',1,'77','hash',NOW,NOW);
 INSERT INTO chat_routes(delivery_id,channel_id,revision) VALUES('dlv_1','chn_1','%[1]s');
 INSERT INTO chat_posts(channel_id,revision,incident_id,item,message,thread,fingerprint,created_at) VALUES
  ('chn_1','%[1]s','inc_1','topic','','7','',NOW),('chn_1','%[1]s','inc_1','card','8','7','old',NOW),('chn_1','%[1]s','inc_1','question:qst_1','9','7','old',NOW),('chn_1','%[1]s','inc_1','pin','','','open:8',NOW);
 INSERT INTO cursors(name,seq,updated_at) VALUES('bot',50,NOW);`, rev), "NOW", fmt.Sprint(storetest.Start.Add(-5*time.Minute).UnixMilli())), func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ch, err := db.Channel(t.Context(), "chn_1")
		check(t, err)
		app := &recorder{full: true}
		r := room{ch, app, rev, "12", "12", "Example", "12", nil}
		s := &Service{DB: db, Clock: clk, Log: slog.Default(), Ready: func(context.Context) bool { return true }, Conversation: answering{db: db}}
		pager(t, s, db, clk)
		check(t, s.syncRoom(t.Context(), r))
		for _, p := range app.sent() {
			if p.Message == "" {
				t.Errorf("it was posted once more: %+v", p)
			}
		}
		answers := func(update int64, text string) string {
			u := says(update, 9, text)
			u.Thread = "7"
			take(t, s, []room{r}, u)
			q, err := db.Question(t.Context(), "qst_1")
			check(t, err)
			return q.Answer
		}
		if got := answers(49, "From before the upgrade."); got != "" {
			t.Error("an update counted a second time:", got)
		}
		if got := answers(50, "Yes, it is."); got != "Yes, it is." {
			t.Error("the next update was lost:", got)
		}
	})
}

// What was posted is compared with these. If they change, the next version edits every message there
// is, and the ones from before a rollback again.
func TestFingerprintsStayTheSame(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 4, 5, 0, time.UTC)
	for want, p := range map[string]post{
		"134e18f448842c31791ae3ddf28229abbd5440bf32c3325565392e51c0765768": {
			Kind: "card", Title: "Photos is down", State: channels.State{Severity: "major", Status: "investigating"}, Since: at,
			Facts:   []fact{{Label: "Affected", Value: "Photos", At: at, After: "."}},
			Body:    []block{{Kind: "fold", Summary: "Recent steps", At: at, Children: []block{{Text: "a", Spans: []span{{Text: "b", Bold: true, At: at}}}}}},
			Buttons: []button{{Label: "Take over", Value: "take", Style: "primary"}, {Label: "Open", URL: "https://firstline.example", Row: 1}},
		},
		"00ddbdf3853ec2df3a3049b291d1a2bcb15f17447270fcbbce767328563424cd": {
			Kind: "approval", Title: "Restart photos?", Code: "docker restart photos", Buttons: []button{{Label: "Approved by Sam", Done: true}},
		},
	} {
		if got := fingerprint(p); got != want {
			t.Errorf("the fingerprint of a %s is %s", p.Kind, got)
		}
	}
}
