package vault

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestVault(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ctx := context.Background()
		box, err := secretbox.New(strings.Repeat("k", 32))
		if err != nil {
			t.Fatal(err)
		}
		v := New(s, box, map[string]string{"from_env": "e"})
		if err := v.Put(ctx, domain.System, "ntfy_token", "hunter2"); err != nil {
			t.Fatal(err)
		}
		if got, err := v.Secret(ctx, "ntfy_token"); err != nil || got != "hunter2" {
			t.Fatalf("%q %v", got, err)
		}
		if sealed, _ := s.SealedSecret(ctx, "ntfy_token"); strings.Contains(sealed, "hunter2") {
			t.Fatal("stored in the clear")
		}
		for i, want := range []string{"one", "one"} {
			got, err := v.Ensure(ctx, core.SecretSetupToken, func() (string, error) { return []string{"one", "two"}[i], nil })
			if err != nil || got != want {
				t.Fatalf("%q %v", got, err)
			}
		}
		if names, err := v.Names(ctx); err != nil || !slices.Equal(names, []string{"from_env", "ntfy_token"}) {
			t.Fatalf("%v %v", names, err)
		}
		if err := v.Put(ctx, domain.System, core.SecretSetupToken, "mine"); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("replaced a generated secret: %v", err)
		}
		if err := v.Put(ctx, domain.System, "from_env", "mine"); err == nil {
			t.Fatal("replaced a secret the environment sets")
		}
		for _, test := range []struct {
			saved map[string]bool
			want  bool
		}{
			{map[string]bool{"enabled": true}, true}, {map[string]bool{"web": false}, false},
		} {
			if err := s.PutSetting(ctx, "responder", test.saved, false); err != nil {
				t.Fatal(err)
			}
			if got, err := v.Settings(ctx); err != nil || got.Responder.Web != test.want {
				t.Fatalf("web: %+v, %v", got.Responder, err)
			}
		}
		// A partly stored section keeps defaults for the rest.
		if err := s.PutSetting(ctx, "correlation", map[string]int{"graceSeconds": 5}, false); err != nil {
			t.Fatal(err)
		}
		got, err := v.Settings(ctx)
		if err != nil || got.Correlation.GraceSeconds != 5 || got.Correlation.GroupSeconds != 300 || got.Responder.Mode != domain.ModeObserve {
			t.Fatalf("%+v %v", got, err)
		}
	})
}
