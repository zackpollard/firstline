package module

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/api"
	made "github.com/zackpollard/firstline/internal/plugin/module/moduletest"
)

const mb = 1 << 20

// A call gets up to 64 MB, and all of it is back when it's over, however it ends.
func TestMemory(t *testing.T) {
	const pages = 64 * mb / page
	for what, c := range map[string]struct {
		file made.Module
		says string
	}{
		"all of it":     {made.Module{Pages: 1, Then: slices.Concat(made.Grow(pages-1), made.Touch(pages)), Says: [][2]string{seven}}, ""},
		"in steps":      {made.Module{Pages: 1, Then: slices.Concat(made.Grow(100), made.Grow(200), made.Grow(0), made.Touch(301)), Says: [][2]string{seven}}, ""},
		"more":          {made.Module{Pages: 1, Then: made.Grow(pages), Says: [][2]string{seven}}, "unreachable"},
		"a trap":        {made.Module{Pages: 1, Then: slices.Concat(made.Grow(pages-1), made.Trap)}, "unreachable"},
		"a trap before": {made.Module{Pages: pages, First: made.Trap}, "unreachable"},
		"all at once":   {made.Module{Pages: pages, Says: [][2]string{seven}}, ""},
	} {
		p := load(t, c.file.Bytes())
		_, err := store(p, nobody).Do(t.Context(), "x", nil, nil)
		if (err == nil) != (c.says == "") || err != nil && !strings.Contains(why(err), c.says) {
			t.Errorf("%s: %s", what, why(err))
		}
		if n := p.room.used.Load(); n != 0 {
			t.Errorf("%s: %d bytes aren't back", what, n)
		}
	}
}

// Whoever goes without because others have the memory hears so, and whoever wants more than there is
// doesn't blame them.
func TestShort(t *testing.T) {
	ask := [2]string{`{"op":"http","method":"GET","url":"https://store.example.com/"}`}
	for what, file := range map[string]made.Module{
		"grows":  {Pages: 1, First: made.Grow(8*mb/page - 1), Says: [][2]string{ask, seven}},
		"starts": {Pages: 8 * mb / page, Says: [][2]string{ask, seven}},
	} {
		p := load(t, file.Bytes())
		p.room.most = 12 * mb
		first := make(chan struct{})
		var second error
		out, err := store(p, func(ctx context.Context, _ api.Ask, _ []byte) (api.Answer, []byte) {
			go func() {
				_, second = store(p, nobody).Do(ctx, "x", nil, nil)
				close(first)
			}()
			<-first
			return api.Answer{}, nil
		}).Do(t.Context(), "x", nil, nil)
		if err != nil || string(out) != "7" {
			t.Errorf("%s: %s", what, why(err))
		}
		if _, ok := errors.AsType[*Short](second); !ok {
			t.Errorf("%s: %s", what, why(second))
		}
		if _, err := store(p, nobody).Do(t.Context(), "x", nil, nil); err != nil {
			t.Errorf("%s alone: %s", what, why(err))
		}
		p.room.most = 4 * mb
		_, err = store(p, nobody).Do(t.Context(), "x", nil, nil)
		if _, short := errors.AsType[*Short](err); err == nil || short {
			t.Errorf("%s with too little: %s", what, why(err))
		}
		if n := p.room.used.Load(); n != 0 {
			t.Errorf("%s: %d bytes aren't back", what, n)
		}
	}
}
