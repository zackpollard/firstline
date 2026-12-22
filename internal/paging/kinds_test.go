package paging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// siren repeats a page by itself and can't be asked about it. Its settings hold nothing that
// stopping it needs, and its errors say more than they should.
type siren struct {
	client integration.HTTP
	key    string
}

const sirenKey = "synthetic-credential"

func (s siren) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	if err := channels.Post(ctx, s.client, "https://siren.invalid/start", m.Title, nil); err != nil {
		return channels.Result{}, errors.New("the siren refused " + s.key)
	}
	return channels.Result{Ref: "ref-1", CancelToken: "stop-1"}, nil
}

func init() {
	info := func(kind string, fields ...integration.Field) integration.Info {
		return integration.Info{Kind: kind, Name: "Siren", Description: "A test.", Docs: "docs/integrations.md", Fields: fields}
	}
	loud := info("siren", integration.Optional("key", "Key", "secret"))
	loud.Capabilities = []integration.Capability{{Name: "repeat"}}
	channels.Register(channels.Definition{
		Info: loud, Example: "{}", Repeat: time.Hour,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel { return siren{s.HTTP(), cfg["key"]} },
		Cancel: func(ctx context.Context, c integration.HTTP, token, ref string) error {
			return channels.Post(ctx, c, "https://siren.invalid/stop/"+ref, token, nil)
		},
	})
}

// A channel that can't be polled still has to be told when to stop, with its own settings gone.
func TestRepeatsStopWithoutAReceipt(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		c := f.channel(f.u, "siren", "{}")
		f.policy(1, f.u)
		var stopped atomic.Int32
		f.route(func(_ http.ResponseWriter, r *http.Request) {
			var token string
			if r.URL.Path == "/stop/ref-1" && json.NewDecoder(r.Body).Decode(&token) == nil && token == "stop-1" {
				stopped.Add(1)
			}
		})
		p := f.request(false)
		f.tick()
		if d := f.latest().Deliveries[0]; d.Status != domain.DeliverySent || d.CancelTokenEnc == "" {
			t.Fatalf("%+v", d)
		}
		f.ack(*p, f.u)
		must(t, f.s.Channels().Delete(f.ctx, domain.System, c.ID))
		f.tick()
		if d := f.latest().Deliveries[0]; stopped.Load() != 1 || d.CancelTokenEnc != "" || d.ProviderRef != "" {
			t.Fatalf("stopped %d times: %+v", stopped.Load(), d)
		}
	})
}

// What a provider says about a failure is logged, stored and shown.
func TestProviderErrorsHideCredentials(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		var logs bytes.Buffer
		f.s.d.Log = slog.New(slog.NewTextHandler(&logs, nil))
		c := f.channel(f.u, "siren", `{"key":"`+sirenKey+`"}`)
		f.policy(1, f.u)
		f.route(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
		err := f.s.Channels().Test(f.ctx, c.ID)
		f.request(false)
		f.tick()
		stored, dbErr := f.db.Channel(f.ctx, c.ID)
		must(t, dbErr)
		for where, text := range map[string]string{"answer": err.Error(), "channel": stored.LastError, "delivery": f.latest().Deliveries[0].Error} {
			if !strings.Contains(text, "it contains a credential") || strings.Contains(text, sirenKey) {
				t.Errorf("%s: %q", where, text)
			}
		}
		if strings.Contains(logs.String(), sirenKey) {
			t.Error(logs.String())
		}
	})
}

// A channel from another version of Firstline fails at once and in words, so the next person
// is paged without a wait. It can be edited, switched off and deleted.
func TestChannelOfAnUnknownKind(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		next := f.user("Grace", domain.RoleResponder)
		f.policy(1, f.u, next)
		old := domain.Channel{ID: id.New("chn"), UserID: f.u.ID, Kind: "gone", Name: "Old phone", Enabled: true, ConfigEnc: "sealed", Summary: "Gone"}
		must(t, f.db.PutChannel(f.ctx, &old))
		f.email(next)
		f.request(false)
		f.tick()
		const want = `this version of Firstline has no paging channel called "gone"`
		d := f.latest().Deliveries[0]
		if d.Status != domain.DeliveryFailed || d.Attempts != 1 || d.Error != want || f.out.count() != 1 {
			t.Fatalf("%+v, %d mails", d, f.out.count())
		}
		if err := f.s.Channels().Test(f.ctx, old.ID); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(err)
		}
		old.Name, old.Enabled = "Retired phone", false
		if got, err := f.s.Channels().Update(f.ctx, domain.System, old, nil); err != nil || got.Name != "Retired phone" || got.Enabled {
			t.Errorf("%+v %v", got, err)
		}
		if _, err := f.s.Channels().Update(f.ctx, domain.System, old, []byte("{}")); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(err)
		}
		f.ack(f.latest(), next)
		must(t, f.s.Channels().Delete(f.ctx, domain.System, old.ID))
	})
}

// Nobody can stop a repeat through a kind that's gone. It mustn't hold its owner for ever.
func TestRepeatOfAnUnknownKindIsForgotten(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.channel(f.u, "siren", "{}")
		f.policy(1, f.u)
		f.route(func(http.ResponseWriter, *http.Request) {})
		p := f.request(false)
		f.tick()
		f.exec("UPDATE page_deliveries SET channel_kind='gone'")
		f.ack(*p, f.u)
		f.tick()
		if d := f.latest().Deliveries[0]; d.CancelTokenEnc != "" || d.ProviderRef != "" {
			t.Fatalf("%+v", d)
		}
	})
}
