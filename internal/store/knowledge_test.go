package store_test

import (
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestRunbookCheckPatterns(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		book := domain.Runbook{Slug: "photos", Checks: []string{"photos*web"}}
		must(t, db.PutRunbook(t.Context(), &book))
		for name, want := range map[string]int{"Photos / Web": 1, "PHOTOSweb": 1, "Photos / API": 0, "Other Photos Web": 0} {
			got, err := db.RunbooksFor(t.Context(), nil, []string{name})
			must(t, err)
			if len(got) != want {
				t.Errorf("%q matched %d runbooks, want %d", name, len(got), want)
			}
		}
	})
}
