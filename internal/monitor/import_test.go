package monitor

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/monitor/importers"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// other is a tool that sends its alerts here.
type other struct {
	t  *testing.T
	s  *Service
	id string
}

func newOther(t *testing.T, s *Service, kind domain.SourceKind, name string) other {
	t.Helper()
	src := domain.Source{Kind: kind, Name: name, Enabled: true}
	must(t, s.Store.CreateSource(t.Context(), &src, id.Hash(name)))
	return other{t, s, src.ID}
}

// says has the tool send an alert, and returns the check for it.
func (o other) says(key, name string, state domain.CheckState) domain.Check {
	o.t.Helper()
	must(o.t, o.s.Sink.Record(o.t.Context(), o.id, "", []domain.Signal{{ExternalKey: key, Name: name, State: state}}))
	c, err := o.s.Store.CheckByKey(o.t.Context(), o.id, key)
	must(o.t, err)
	return c
}

func (o other) configure(c domain.Check, change func(*domain.Check)) domain.Check {
	o.t.Helper()
	c.Configured = true
	change(&c)
	must(o.t, o.s.Store.ConfigureCheck(o.t.Context(), &c))
	return c
}

func component(t *testing.T, db *store.Store, slug string) string {
	t.Helper()
	c := domain.Component{Slug: slug, Name: slug}
	must(t, db.PutComponent(t.Context(), &c))
	return c.ID
}

func proposal(key string, m domain.Monitor) importers.Proposal {
	m.Enabled = true
	return importers.Proposal{Key: key, Monitor: m}
}

func web(name, url string) domain.Monitor {
	return domain.Monitor{Name: name, Kind: domain.MonitorHTTP, IntervalSeconds: 60, Config: domain.MonitorConfig{URL: url}}
}

func job(name, slug string) domain.Monitor {
	return domain.Monitor{Name: name, Kind: domain.MonitorHeartbeat, Slug: slug, IntervalSeconds: 3600}
}

func TestProposals(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		add(t, s, web("Photos", "https://photos.example/"))
		add(t, s, job("Backup", "backup"))
		uuid := strings.ToUpper(runA)
		_, err := s.Import(t.Context(), domain.System, "healthchecks", []core.MonitorImport{{Key: runB, TheirName: "Sync", Address: runB, Name: "Sync", Kind: domain.MonitorHeartbeat, IntervalSeconds: 60}})
		must(t, err)
		long := strings.Repeat("ä", 120)
		scheduled := job("Yearly", "")
		scheduled.IntervalSeconds, scheduled.Config.Schedule = 0, "0 3 L * *"
		refused := web("Queue", "")
		cases := []struct {
			name    string
			monitor domain.Monitor
			address string
			as      string // the new one's name
			said    string // why not, or what's different
		}{
			{"a new one", web("Wiki", "https://wiki.example/"), "", "Wiki", ""},
			{"one that's here", web("Photos", "https://photos.example/"), "", "", "It's here already, as Photos."},
			{"another with its name", web("Photos", "https://photos.example/api"), "", "Photos 2", "so it's called Photos 2."},
			{"and one more", web("Photos", "https://photos.example/api"), "", "Photos 3", "so it's called Photos 3."},
			{"a job that's here", job("Backup", ""), "", "", "It's here already, as Backup."},
			{"one with an address of its own", job("Backup", ""), uuid, "Backup 2", "so it's called Backup 2."},
			{"an address that's here", job("Copy", ""), strings.ToUpper(runB), "", "It's here already, as Sync."},
			{"a slug that's here", job("Nightly", "backup"), "", "Nightly", "Another monitor has its slug, backup"},
			{"a free slug", job("Weekly", "weekly"), "", "Weekly", ""},
			{"a slug from the same list", job("Monthly", "weekly"), "", "Monthly", "Another monitor has its slug, weekly"},
			{"what the importer refuses", refused, "", "", "Nothing checks this."},
			{"no host", web("Empty", "https://"), "", "", "Firstline can't take its settings: expected an HTTP or HTTPS URL without credentials."},
			{"a schedule", scheduled, "", "", "Its schedule uses L, W, # or ?"},
			{"a key in the address", web("Feed", "https://feed.example/?token=private-value"), "", "", "Add it by hand"},
			{"a key by another name", web("Map", "https://maps.example/tiles?key=private-value"), "", "", "Add it by hand"},
			{"a signature", web("Function", "https://fn.example/health?v=1&sig=private-value"), "", "", "Add it by hand"},
			{"a code", web("Function", "https://fn.example/health?code=private-value"), "", "", "Add it by hand"},
			{"a key in the path", web("Hook", "https://hooks.example/services/T000/B000/a1B2c3D4e5F6g7H8i9J0k1L2"), "", "", "Add it by hand"},
			{"a shorter one", web("Hook", "https://hooks.example/a1B2-c3D4_e5F6g7H8"), "", "", "Add it by hand"},
			{"a UUID in the path", web("Hook", "https://hooks.example/webhook/"+uuid), "", "", "Add it by hand"},
			{"words in the path", web("Article", "https://blog.example/2026/12/how-we-moved-everything-to-3-new-servers?page=2&lang=en"), "", "Article", ""},
			{"a long host", web("Bucket", "https://d111111abcdef8a1b2c3d4e5f6a7b8.cdn.example/health"), "", "Bucket", ""},
			{"a long name", web(long, "https://long.example/"), "", strings.Repeat("ä", 100), "Its name is cut to 100 characters."},
			{"another long one", web(long[:200], "https://long.example/2"), "", strings.Repeat("ä", 98) + " 2", "so it's called"},
			{"lines in a name", web("  Two \n lines\x00 ", "https://two.example/"), "", "Two lines", ""},
		}
		in := make([]importers.Proposal, len(cases))
		for i, tc := range cases {
			in[i] = importers.Proposal{Key: "1", Address: tc.address, Monitor: tc.monitor}
			if tc.name == "what the importer refuses" {
				in[i].Refused = tc.said
			}
		}
		got, err := s.propose(t.Context(), "kuma", in)
		must(t, err)
		for i, tc := range cases {
			v := got[i]
			said := v.Refused + strings.Join(v.Changed, " ")
			if !strings.Contains(said, tc.said) || tc.said == "" && said != "" || strings.Contains(said, "private-value") {
				t.Errorf("%s: %q", tc.name, said)
			}
			if tc.as == "" {
				if v.Monitor != nil || v.Refused == "" {
					t.Errorf("%s comes in: %+v", tc.name, v)
				}
				continue
			}
			if v.Refused != "" || v.Monitor == nil || v.Monitor.Name != tc.as || v.Monitor.Address != strings.ToLower(tc.address) {
				t.Errorf("%s: %+v", tc.name, v)
			}
		}
	})
}

// The new monitor counts like the old check does, or like it would.
func TestProposalsTakeOverTheOldCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		photos, nas, rest := component(t, db, "photos"), component(t, db, "nas"), component(t, db, "rest")
		kuma := newOther(t, s, "kuma", "Kuma")
		degraded := domain.ImpactDegraded
		old := kuma.configure(kuma.says("1", "Photos", domain.CheckFiring), func(c *domain.Check) {
			c.ComponentID, c.Impact, c.GraceSeconds, c.Name = &photos, &degraded, new(int64(120)), "Our photos"
		})
		muted := kuma.configure(kuma.says("2", "Lab", domain.CheckOK), func(c *domain.Check) { c.Muted = true })
		kuma.says("3", "Printer", domain.CheckOK)
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{
			{SourceID: new(domain.BuiltinSourceID), MatchName: "nas*", Muted: true},
			{SourceID: &kuma.id, MatchName: "nas*", ComponentID: &nas},
			{SourceID: new(domain.BuiltinSourceID), MatchName: "wiki", ComponentID: &rest},
			{MatchLabels: map[string]string{"host": "atlas"}, ComponentID: &rest, GraceSeconds: new(int64(5))},
		}))
		in := []importers.Proposal{
			proposal("1", web("Photos", "https://photos.example/")),
			proposal("2", web("Lab", "https://lab.example/")),
			proposal("3", web("Scanner", "https://scanner.example/")), // number 3 of another Kuma
			proposal("4", web("nas disk", "https://nas.example/")),
			proposal("5", web("Wiki", "https://wiki.example/")),
			proposal("6", web("Clock", "https://clock.example/")),
			proposal("7", web("Bell", "https://bell.example/")),
		}
		in[5].Labels = map[string]string{"host": "atlas"}
		want := []placed{
			{core.CheckSettings{ComponentID: &photos, Impact: &degraded, GraceSeconds: new(int64(120))}, false, &old},
			{core.CheckSettings{}, true, &muted},
			{}, {CheckSettings: core.CheckSettings{ComponentID: &nas}}, {CheckSettings: core.CheckSettings{ComponentID: &rest}},
			{CheckSettings: core.CheckSettings{ComponentID: &rest, GraceSeconds: new(int64(5))}}, {},
		}
		got, err := s.propose(ctx, "kuma", in)
		must(t, err)
		var chosen []core.MonitorImport
		for i, w := range want {
			oldID := ""
			if w.old != nil {
				oldID = w.old.ID
			}
			if !reflect.DeepEqual(got[i].Check, w.CheckSettings) || got[i].Muted != w.muted || got[i].OldCheckID != oldID {
				t.Errorf("%s: %+v", got[i].TheirName, got[i])
			}
			chosen = append(chosen, *got[i].Monitor)
		}

		made, err := s.Import(ctx, domain.UserActor("ada"), "kuma", chosen)
		must(t, err)
		for i, w := range want {
			m := reload(t, db, made[i].Monitor)
			c, err := db.Check(ctx, m.CheckID)
			must(t, err)
			if !c.Muted || !c.Configured || m.Comparing == w.muted || !m.Enabled || made[i].URL != "" {
				t.Errorf("%+v %+v", m, c)
			}
			if settings := (core.CheckSettings{ComponentID: c.ComponentID, Impact: c.Impact, GraceSeconds: c.GraceSeconds}); !reflect.DeepEqual(settings, w.CheckSettings) {
				t.Errorf("%s: %+v", m.Name, c)
			}
		}
		// With two of them, a number and a name can mean either, and so can a rule for one.
		second := newOther(t, s, "kuma", "Second Kuma")
		second.says("1", "Photos", domain.CheckOK)
		got, err = s.propose(ctx, "kuma", []importers.Proposal{proposal("1", web("Photos", "https://other.example/")), proposal("4", web("nas", "https://other.example/"))})
		must(t, err)
		if got[0].OldCheckID != "" || got[0].Check != (core.CheckSettings{}) || got[1].Check != (core.CheckSettings{}) || !got[1].Muted {
			t.Errorf("%+v", got)
		}
	})
}

// A job keeps the end of its address, and one that has to change gets a new one.
func TestImportedJobs(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		in := []core.MonitorImport{
			{Key: runA, TheirName: "Backup", Address: strings.ToUpper(runA), Name: "Backup", Kind: domain.MonitorHeartbeat, Slug: "backup", IntervalSeconds: 3600, Enabled: true},
			{Key: "7", TheirName: "Sync", Name: "Sync", Kind: domain.MonitorHeartbeat, IntervalSeconds: 3600, Enabled: true},
			{Key: "8", TheirName: "Off", Name: "Off", Kind: domain.MonitorHeartbeat, IntervalSeconds: 3600},
		}
		made, err := s.Import(ctx, domain.System, "healthchecks", in)
		must(t, err)
		if made[0].URL != "https://fl.example/ping/"+runA || !strings.HasPrefix(made[1].URL, "https://fl.example/hb/flhb_") || made[2].Monitor.Enabled {
			t.Fatalf("%+v", made)
		}
		// The end of its address is kept nowhere, whatever it was brought in by.
		if key := reload(t, db, made[0].Monitor).ComparedWith.Key; key != id.Hash(runA) {
			t.Error(key)
		}
		for i, link := range []string{made[0].URL, made[1].URL} {
			ping(t, s, "GET", strings.TrimPrefix(link, "https://fl.example"), 200)
			m := reload(t, db, made[i].Monitor)
			if m.LastRunAt == nil || m.TokenHint != id.Hint(link) || m.Slug != in[i].Slug {
				t.Errorf("%+v", m)
			}
			checkState(t, db, m.CheckID, domain.CheckOK)
		}

		// Everything is checked again, and one that can't come in keeps out the rest.
		for want, change := range map[string]func(*core.MonitorImport){
			"monitors[1].name: there's already a monitor called Backup": func(m *core.MonitorImport) { m.Name = "Backup" },
			"monitors[1].name: there's already a monitor called First":  func(m *core.MonitorImport) { m.Name = "First" },
			"monitors[1].slug: another monitor has backup":              func(m *core.MonitorImport) { m.Slug = "backup" },
			"monitors[1].address: it's here already, as Backup":         func(m *core.MonitorImport) { m.Address = runA },
			"monitors[1].address: expected the UUID":                    func(m *core.MonitorImport) { m.Address = "private-value" },
			"monitors[1].intervalSeconds: must be":                      func(m *core.MonitorImport) { m.IntervalSeconds = 1 },
			"monitors[1].config.hostname: expected a name":              func(m *core.MonitorImport) { m.Kind, m.Slug = domain.MonitorPing, "" },
			"monitors[1].address: expected the UUID that": func(m *core.MonitorImport) {
				*m = core.MonitorImport{Name: "Web", Kind: "tcp", Address: runB, IntervalSeconds: 60, Config: domain.MonitorConfig{Address: "a.example:1"}}
			},
		} {
			second := core.MonitorImport{Name: "Second", Kind: domain.MonitorHeartbeat, Slug: "second", IntervalSeconds: 60, Enabled: true}
			change(&second)
			_, err := s.Import(ctx, domain.System, "healthchecks", []core.MonitorImport{{Name: "First", Kind: domain.MonitorHeartbeat, IntervalSeconds: 60}, second})
			if err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "private-value") {
				t.Errorf("want %s: %v", want, err)
			}
		}
		if list, err := s.List(ctx); err != nil || len(list) != 3 {
			t.Error(len(list), err)
		}
		if _, err := s.Import(ctx, domain.System, "abacus", in); err == nil || !strings.Contains(err.Error(), `no importer called "abacus"`) {
			t.Error(err)
		}
	})
}

func TestUploads(t *testing.T) {
	db, clk := storetest.New(t)
	s := service(t, db, clk)
	s.DataDir = filepath.Join(t.TempDir(), "data [1]")
	left := func() (names []string) {
		t.Helper()
		list, err := os.ReadDir(s.DataDir)
		must(t, err)
		for _, f := range list {
			names = append(names, f.Name())
		}
		return names
	}
	refused := func(what, want string, file io.Reader, size int64) {
		t.Helper()
		_, err := s.PreviewImportFile(t.Context(), "kuma", file, size)
		var invalid *domain.InvalidError
		if !errors.As(err, &invalid) || invalid.Field != "file" || !strings.HasPrefix(invalid.Message, want) {
			t.Errorf("%s: %v", what, err)
		}
		if names := left(); len(names) != 0 {
			t.Error(what, "leaves", names)
		}
	}
	const smaller = " Firstline only needs the monitors. This makes a small copy with those: node -e \"new "
	unread := iotest.ErrReader(errors.New("it was read"))
	refused("another file", "This isn't Uptime Kuma's kuma.db.", strings.NewReader("private-value"), -1)
	refused("half a file", "It didn't arrive in full.", io.MultiReader(strings.NewReader("SQLite format 3\x00"), iotest.ErrReader(io.ErrUnexpectedEOF)), 1<<20)
	refused("5 GB", "It's larger than 4 GB."+smaller, unread, 5<<30)
	refused("a full disk", "There isn't enough free space for it on Firstline's disk."+smaller, iotest.ErrReader(&os.PathError{Op: "write", Path: "/data", Err: syscall.ENOSPC}), -1)

	// None of it stays in memory. A real one has gigabytes.
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	refused("64 MB of nothing", "This isn't Uptime Kuma's kuma.db.", io.LimitReader(zeros{}, 64<<20), -1)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 16<<20 {
		t.Errorf("it takes %d MB of memory", used>>20)
	}
	s.fileLimit = 1 << 20
	refused("one that doesn't say how large it is", "It's larger than 4 GB."+smaller, zeros{}, -1)
	s.fileLimit = 1 << 62
	refused("more than the disk has", "There isn't enough free space for it on Firstline's disk."+smaller, unread, 1<<60)
	s.fileLimit = fileLimit

	path, err := s.keepUpload(strings.NewReader("private-value"), -1)
	must(t, err)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Error(info, err)
	}
	must(t, os.WriteFile(filepath.Join(s.DataDir, "firstline.db"), nil, 0o600))
	must(t, s.RemoveUploads())
	if names := left(); !reflect.DeepEqual(names, []string{"firstline.db"}) {
		t.Error(names)
	}
	s.DataDir = filepath.Join(s.DataDir, "missing")
	must(t, s.RemoveUploads())

	// Each is asked for what it needs.
	for want, err := range map[string]error{
		"settings: Uptime Kuma needs its file instead": func() error { _, err := s.PreviewImport(t.Context(), "kuma", nil); return err }(),
		"file: Healthchecks has none to read": func() error {
			_, err := s.PreviewImportFile(t.Context(), "healthchecks", strings.NewReader(""), 0)
			return err
		}(),
		"settings.key: is required": func() error { _, err := s.PreviewImport(t.Context(), "healthchecks", nil); return err }(),
	} {
		if err == nil || err.Error() != want {
			t.Errorf("want %s: %v", want, err)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
