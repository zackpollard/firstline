package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestMemoryAPI(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		const body = `{"title":"Queue","kind":"fact","body":"Worker stalled","components":["photos"]}`
		var m domain.Memory
		c.request(t, domain.RoleViewer, "POST", "/memories", body, 403, nil)
		c.request(t, domain.RoleResponder, "POST", "/memories", body, 200, &m)
		if m.Status != "confirmed" || m.ConfirmedBy == nil || m.Version != 1 {
			t.Fatal(m)
		}
		path := "/memories/" + m.ID
		c.request(t, domain.RoleResponder, "PUT", path, `{"version":1,"body":"Two workers stalled"}`, 200, &m)
		c.request(t, domain.RoleResponder, "POST", path+"/retire", `{"version":1}`, 409, nil)
		var list []domain.Memory
		c.request(t, domain.RoleViewer, "GET", "/memories?words=two&kind=fact&component=photos&status=confirmed&limit=1", "", 200, &list)
		if len(list) != 1 || list[0].UseCount != 0 {
			t.Fatal(list)
		}
		c.request(t, domain.RoleViewer, "GET", "/memories?before="+m.ID, "", 200, &list)
		if len(list) != 0 {
			t.Fatal(list)
		}
		c.request(t, domain.RoleResponder, "POST", path+"/confirm", `{"version":2}`, 200, nil)
		c.request(t, domain.RoleResponder, "POST", path+"/retire", `{"version":3}`, 200, nil)
		var d MemoryDetail
		c.request(t, domain.RoleViewer, "GET", path, "", 200, &d)
		if d.Memory.Status != "retired" {
			t.Fatal(d)
		}
		c.request(t, domain.RoleResponder, "DELETE", path+"?version=4", "", 204, nil)
		c.request(t, domain.RoleViewer, "GET", path, "", 404, nil)
	})
}

func TestMemoryContradictions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		var a, b domain.Memory
		c.request(t, domain.RoleResponder, "POST", "/memories", `{"kind":"fact","title":"First","body":"one"}`, 200, &a)
		c.request(t, domain.RoleResponder, "POST", "/memories", fmt.Sprintf(`{"kind":"fact","title":"Second","body":"two","links":[{"relation":"contradicts","targetId":%q},{"relation":"relates_to","targetId":%q}]}`, a.ID, a.ID), 200, &b)
		search := func(word string) []domain.Contradiction {
			t.Helper()
			var list []domain.Memory
			c.request(t, domain.RoleViewer, "GET", "/memories?limit=1&words="+word, "", 200, &list)
			if len(list) != 1 {
				t.Fatal(list)
			}
			return list[0].Contradictions
		}
		if got := search("First"); len(got) != 1 || got[0] != (domain.Contradiction{ID: b.ID, Title: b.Title, Incoming: true}) {
			t.Fatal(got)
		}
		if got := search("Second"); len(got) != 1 || got[0] != (domain.Contradiction{ID: a.ID, Title: a.Title}) {
			t.Fatal(got)
		}
		c.request(t, domain.RoleResponder, "POST", "/memories/"+b.ID+"/retire", `{"version":1}`, 200, nil)
		if got := search("First"); len(got) != 0 {
			t.Fatal(got)
		}
	})
}

func TestChangeMasksCredentials(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := newConsole(s, clk)
		var change domain.Change
		c.request(t, domain.RoleResponder, "POST", "/changes", `{"kind":"deploy","title":"Update to\u0000ken=hunter2","body":"password=hunter2","url":"https://ci:hunter2@example.com","author":"secret=hunter2"}`, 200, &change)
		list, err := s.Changes(t.Context(), clk.Now(), clk.Now().Add(time.Second), 1)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		for _, v := range []domain.Change{change, list[0]} {
			for _, field := range []string{v.Title, v.Body, v.URL, v.Author} {
				if strings.Contains(field, "hunter2") || !strings.Contains(field, "[redacted]") {
					t.Fatal(field)
				}
			}
		}
	})
}
