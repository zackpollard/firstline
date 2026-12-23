package ingest

import (
	"database/sql"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Up to 0.10.0, a check from Healthchecks went by its job's ID, which opens the job's address once
// it has moved here.
func TestJobIDsFromBeforeTheUpgrade(t *testing.T) {
	const (
		named  = "31365bce-8da9-4729-8ff3-aaa71d56b712"
		nobody = "4ba44ddd-ef10-4208-a451-4a6a52a74fc1" // the others have no name either
		filed  = "7d1f6b52-0c8e-4b8e-9a55-0d5f2a1c9e10"
		loose  = "9a0c2f1e-3b7d-4e55-8c21-6f0e4d3b2a19"
		called = "e4eaaaf2-d142-41e2-8f8c-0a1b2c3d4e5f" // but somebody gave its check a name
		other  = "c56a4180-65aa-42ec-a945-5fd21dec0538" // of another kind of source
	)
	var rows strings.Builder
	fmt.Fprintf(&rows, `
 INSERT INTO sources(id,kind,name,token_hash,created_at,updated_at) VALUES('src_hc','healthchecks','Jobs','%s',1,1),('src_web','webhook','Hook','web',1,1);
 INSERT INTO components(id,slug,name,status_since,created_at,updated_at) VALUES('cmp_1','backups','Backups',1,1,1),('cmp_2','files','Files',1,1,1);
 INSERT INTO users(id,email,name,role,created_at,updated_at) VALUES('usr_1','oncall@example.invalid','On call','admin',1,1);
`, id.Hash("hook"))
	fmt.Fprintf(&rows, `
 INSERT INTO incidents(id,number,title,public_title,summary,postmortem,status,severity,opened_at,active_since,updated_at) VALUES
  ('inc_1',1,'Check “%[2]s” is firing','','%[2]s and %[1]s failed','See %[2]s','investigating','major',1,1,1);
 INSERT INTO checks(id,source_id,external_key,name,component_id,impact,grace_seconds,muted,configured,state,state_since,incident_id,last_seen_at,created_at,labels) VALUES
  ('chk_named','src_hc','%[1]s','Backup','cmp_1','degraded',120,FALSE,TRUE,'ok',1,NULL,1,1,'{}'),
  ('chk_nobody','src_hc','%[2]s','%[2]s','cmp_1',NULL,60,FALSE,FALSE,'firing',1,'inc_1',1,1,'{}'),
  ('chk_filed','src_hc','%[3]s','%[3]s','cmp_2',NULL,NULL,FALSE,FALSE,'ok',1,NULL,1,1,'{}'),
  ('chk_loose','src_hc','%[4]s','%[4]s',NULL,NULL,NULL,FALSE,FALSE,'ok',1,NULL,1,1,'{}'),
  ('chk_called','src_hc','%[5]s','Called','cmp_2',NULL,NULL,TRUE,TRUE,'ok',1,NULL,1,1,'{}'),
  ('chk_other','src_web','%[6]s','%[6]s',NULL,NULL,NULL,FALSE,TRUE,'ok',1,NULL,1,1,'{}'),
  ('chk_script','src_hc','nightly','nightly',NULL,NULL,NULL,FALSE,TRUE,'ok',1,NULL,1,1,'{}');
 INSERT INTO incident_checks(incident_id,check_id,joined_at,counted_component) VALUES('inc_1','chk_nobody',1,'cmp_1');
 INSERT INTO check_rules(id,position,source_id,match_name,component_id,grace_seconds,muted,managed,created_at,updated_at) VALUES
  ('crl_1',1,'src_hc','%[2]s','cmp_1',60,FALSE,FALSE,1,1),
  ('crl_2',2,NULL,'%[3]s','cmp_2',NULL,FALSE,TRUE,1,1),
  ('crl_3',3,NULL,'*job*',NULL,NULL,TRUE,FALSE,1,1);
 INSERT INTO timeline(id,incident_id,kind,actor_kind,title,body,data,created_at) VALUES('tml_1','inc_1','check','system','Check “%[2]s” is firing','','{"name":"%[2]s"}',1);
 INSERT INTO updates(id,incident_id,status,body,actor_kind,created_at) VALUES('upd_1','inc_1','investigating','%[2]s failed','agent',1);
 INSERT INTO pages(id,incident_id,urgency,status,title,body,reasons,created_at,updated_at) VALUES('pag_1','inc_1','urgent','active','Check “%[2]s” is firing','%[2]s','[{"text":"%[2]s"}]',1,1);
 INSERT INTO questions(id,incident_id,body,options,answer,status,created_at) VALUES('qst_1','inc_1','Is %[2]s new?','["%[2]s"]','%[1]s','answered',1);
 INSERT INTO tool_calls(id,incident_id,actor_kind,tool,class,args,reason,decision,status,output,requested_at) VALUES('tcl_1','inc_1','agent','get_checks','read','{"q":"%[2]s"}','%[2]s','allow','succeeded','{"externalKey":"%[1]s","payload":"{\"code\":\"%[1]s\"}"}',1);
 INSERT INTO responder_runs(id,incident_id,engine,model,mode,status,created_at,updated_at) VALUES('run_1','inc_1','anthropic','m','act','ended',1,1);
 INSERT INTO responder_messages(id,incident_id,direction,kind,body,created_at,deliver_after) VALUES('msg_1','inc_1','in','event','%[2]s is firing',1,1);
 INSERT INTO engine_transcripts(run_id,messages,updated_at) VALUES('run_1','[{"text":"%[1]s"}]',1);
 INSERT INTO runbooks(id,slug,title,body,checks,created_at,updated_at) VALUES('rbk_1','jobs','Jobs','Look at the disk','["%[2]s"]',1,1);
 INSERT INTO changes(id,kind,title,body,occurred_at,created_at) VALUES('chg_1','note','Moved %[2]s','%[1]s',1,1);
 INSERT INTO memories(id,title,title_key,body,kind,components,status,author,author_name,written_at,created_at,updated_at,version) VALUES
  ('mem_1','About %[1]s','about %[1]s','%[1]s is slow','fact','[]','confirmed','{}','',1,1,1,1),
  ('mem_2','About %[5]s','about %[5]s','%[2]s is slow','fact','[]','confirmed','{}','',1,1,1,1);
 INSERT INTO experience(component_id,version,document) VALUES('cmp_1',1,'["%[2]s"]');
 INSERT INTO lessons(incident_id,opening,result) VALUES('inc_1',1,'{"text":"%[2]s"}');
 INSERT INTO subscriptions(id,kind,target,token_hash,created_at) VALUES('sub_1','webhook','x','x',1);
 INSERT INTO notifications(id,subscription_id,event_key,payload,status,created_at) VALUES('ntf_1','sub_1','k','{"title":"%[2]s"}','sent',1);
 INSERT INTO audit(id,actor_kind,action,object_kind,object_id,object_name,created_at) VALUES('aud_1','user','check.update','check','chk_nobody','%[2]s',1);
`, named, nobody, filed, loose, called, other)
	// So many alerts can't be read one by one, and all of them have an ID in them.
	const alerts = 100_000
	fmt.Fprintf(&rows, `
 WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
 INSERT INTO alerts(id,source_id,check_id,idempotency_key,state,title,payload,occurred_at,received_at)
 SELECT 'alt_' || i, 'src_hc', CASE WHEN i %% 2 = 0 THEN 'chk_named' ELSE 'chk_nobody' END, 'key_' || i, 'ok', CASE WHEN i %% 2 = 0 THEN 'Backup' ELSE '%s' END,
  '{"code":"' || CASE WHEN i %% 2 = 0 THEN '%s' ELSE '%s' END || '","name":"","ping":"https://hc.example/ping/' || CASE WHEN i %% 2 = 0 THEN '%s' ELSE '%s' END || '"}', i, i FROM n;`,
		alerts, nobody, named, nobody, named, nobody)

	storetest.UpgradedSQL(t, 8, rows.String(), func(t *testing.T, db *store.Store, clk *clock.Fake, raw *sql.DB) {
		ctx := t.Context()
		s := service(db, clk)
		left := storetest.Dump(t, raw)
		if saved := `run_1|[{"text":"` + named + `"}]|1`; !strings.Contains(left["engine_transcripts"], saved) {
			t.Error("the conversation of a run in progress has changed:", left["engine_transcripts"])
		}
		delete(left, "engine_transcripts")
		for table, rows := range left {
			for _, job := range []string{named, nobody, filed, loose, called} {
				if at := strings.Index(rows, job); at >= 0 {
					t.Errorf("%s still has the ID of a job: %s", table, rows[max(0, at-100):min(len(rows), at+100)])
				}
			}
		}
		if n := strings.Count(left["alerts"], "\n") + 1; n != alerts {
			t.Errorf("%d alerts are left", n)
		}
		unnamed := domain.UnnamedJob(id.Hash(nobody))
		for table, want := range map[string]string{
			"incidents": "|Check “" + unnamed + "” is firing|", "updates": "|" + unnamed + " failed|", "runbooks": `|["` + unnamed + `"]|`,
			"tool_calls": `|{"externalKey":"[redacted]","payload":"{\"code\":\"[redacted]\"}"}|`, "memories": "|About [redacted]|",
			"alerts": "|" + unnamed + `||{"code":"[redacted]","name":"","ping":"https://hc.example/ping/[redacted]"}|`,
		} {
			if !strings.Contains(left[table], want) {
				t.Errorf("%s has no %s", table, want)
			}
		}

		rules, err := db.CheckRules(ctx)
		must(t, err)
		before := map[string]domain.Check{}
		for _, checkID := range []string{"chk_named", "chk_nobody", "chk_filed", "chk_loose", "chk_called", "chk_other", "chk_script"} {
			before[checkID], err = db.Check(ctx, checkID)
			must(t, err)
		}
		if c := before["chk_nobody"]; c.Name != unnamed || c.ExternalKey != id.Hash(nobody) || c.Configured || *c.ComponentID != "cmp_1" || *c.IncidentID != "inc_1" || rules[0].MatchName != unnamed {
			t.Errorf("%+v %+v", c, rules[0])
		}
		if c := before["chk_other"]; c.ExternalKey != other || c.Name != other {
			t.Errorf("another source's check has changed: %+v", c)
		}
		if c := before["chk_script"]; c.ExternalKey != "nightly" || c.Name != "nightly" {
			t.Errorf("%+v", c)
		}
		// The files bring back what they say, and any edit of the rules looks at every check again.
		rules[1].MatchName = filed
		must(t, db.ReplaceCheckRules(ctx, rules))
		must(t, s.ApplyRules(ctx))
		for checkID, was := range before {
			c, err := db.Check(ctx, checkID)
			must(t, err)
			if !reflect.DeepEqual(c.ComponentID, was.ComponentID) || !reflect.DeepEqual(c.Impact, was.Impact) || !reflect.DeepEqual(c.GraceSeconds, was.GraceSeconds) || c.Muted != was.Muted || c.Name != was.Name {
				t.Errorf("%+v, was %+v", c, was)
			}
		}
		// Once the files have the new name, the rule decides again when somebody tells it to. The guide says so.
		rules[1].MatchName, rules[1].Impact = domain.UnnamedJob(id.Hash(filed)), new(domain.ImpactDegraded)
		must(t, db.ReplaceCheckRules(ctx, rules))
		for _, configured := range []bool{true, false} {
			c, err := db.Check(ctx, "chk_filed")
			must(t, err)
			c.Configured = configured
			must(t, db.ConfigureCheck(ctx, &c))
			must(t, s.ApplyRules(ctx))
			c, err = db.Check(ctx, "chk_filed")
			must(t, err)
			if (c.Impact == nil) != configured || *c.ComponentID != "cmp_2" {
				t.Errorf("configured %v: %+v", configured, c)
			}
		}

		// What Healthchecks says next is about the same checks.
		for _, tc := range []struct{ checkID, code, name, status string }{{"chk_named", named, "Backup", "down"}, {"chk_nobody", nobody, "", "up"}} {
			body := fmt.Sprintf(`{"code":%q,"name":%q,"slug":"","status":%q,"now":"2026-12-20T11:59:00+00:00","tags":""}`, tc.code, tc.name, tc.status)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/ingest/hook", strings.NewReader(body)))
			c, err := db.Check(ctx, tc.checkID)
			must(t, err)
			last, err := db.Alerts(ctx, 1, tc.checkID)
			must(t, err)
			if state := map[string]domain.CheckState{"down": domain.CheckFiring, "up": domain.CheckOK}[tc.status]; w.Code != 202 || c.State != state || c.Name != before[tc.checkID].Name || last[0].State != state || last[0].Title != c.Name {
				t.Errorf("%d %s: %+v %+v", w.Code, w.Body, c, last[0])
			}
			if strings.Contains(last[0].Payload, tc.code) || !strings.Contains(last[0].Payload, `"code":"[redacted]"`) {
				t.Error("it keeps", last[0].Payload)
			}
		}
		all, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if len(all) != len(before) {
			t.Errorf("there are %d checks", len(all))
		}
		// Another start has nothing left to do.
		must(t, db.Migrate(ctx))
		if c, err := db.Check(ctx, "chk_named"); err != nil || c.ExternalKey != id.Hash(named) {
			t.Error(c, err)
		}
	})
}
