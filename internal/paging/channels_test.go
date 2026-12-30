package paging

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush"
)

func TestChannelPrivacy(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Header.Get("X-Firstline-Signature") == "" {
				t.Error("unsigned")
			}
			http.Error(w, "supersecret", http.StatusBadGateway)
		}))
		defer server.Close()
		u := f.user("Grace", domain.RoleResponder)
		raw := `{"url":"` + server.URL + `/supersecret","secret":"supersecret"}`
		ch := f.channel(u, "webhook", raw)
		if ch.EndpointHash != "" {
			t.Fatal(ch)
		}
		if ch.ConfigEnc != "" || ch.HookHash != nil {
			t.Fatal("leaked stored channel data")
		}
		db, err := f.db.Channel(f.ctx, ch.ID)
		must(t, err)
		got, err := f.s.d.Box.Open("channel/"+ch.ID, db.ConfigEnc)
		must(t, err)
		if got != raw || strings.Contains(db.ConfigEnc, "supersecret") {
			t.Fatal("channel settings not sealed")
		}
		if _, err = f.s.d.Box.Open("channel/other", db.ConfigEnc); err == nil {
			t.Fatal("movable credentials")
		}
		ch.Name = "Changed"
		saved, err := f.s.Channels().Update(f.ctx, domain.System, ch, nil)
		must(t, err)
		if saved.Name != ch.Name || saved.ConfigEnc != "" {
			t.Fatal(saved)
		}
		if err = f.s.Channels().Test(f.ctx, ch.ID); err == nil || calls.Load() != 0 || !strings.Contains(err.Error(), "private network") {
			t.Fatal(err)
		}
		f.s.d.OutboundAllow = []string{"127.0.0.1"}
		f.restart()
		err = f.s.Channels().Test(f.ctx, ch.ID)
		if err == nil || calls.Load() != 1 || !strings.Contains(err.Error(), "502") || strings.Contains(err.Error(), "supersecret") {
			t.Fatal(err)
		}
		list, err := f.s.Channels().ForUser(f.ctx, u.ID)
		must(t, err)
		b, _ := json.Marshal(list)
		if len(list) != 1 || list[0].ConfigEnc != "" || list[0].TestedAt == nil || !strings.Contains(list[0].LastError, "502") || strings.Contains(string(b), "supersecret") {
			t.Fatal(string(b))
		}
		db.Managed = true
		must(t, f.db.PutChannel(f.ctx, &db))
		if _, err = f.s.Channels().Update(f.ctx, domain.System, ch, nil); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if err = f.s.Channels().Delete(f.ctx, domain.System, ch.ID); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		db.Managed = false
		must(t, f.db.PutChannel(f.ctx, &db))
		must(t, f.s.Channels().Delete(f.ctx, domain.System, ch.ID))
		if _, err = f.db.Channel(f.ctx, ch.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

func TestChannelKinds(t *testing.T) {
	c := New(Deps{}).Channels()
	kinds := c.Kinds()
	if len(kinds) == 0 {
		t.Fatal("no kinds")
	}
	for _, k := range kinds {
		if k.Kind == "email" && (k.Available || k.Unavailable == "") {
			t.Fatal("email available without SMTP")
		}
		// Some need no settings. The console counts on a list all the same.
		if k.Fields == nil || k.Name == "" || k.Description == "" {
			t.Fatal(k)
		}
		needs := slices.ContainsFunc(k.Fields, func(f core.ChannelField) bool { return f.Required })
		if _, err := c.validate(k.Kind, []byte("{}")); (err != nil) != needs {
			t.Fatal("empty config", k.Kind, err)
		}
	}
	for _, tc := range []struct {
		k   domain.ChannelKind
		raw string
	}{
		{"webhook", `{"url":"file:///supersecret","secret":"abc"}`},
		{"discord", `{"url":"https://user:supersecret@example.org"}`},
		{"telegram", `{"chatId":"abc","botToken":"supersecret"}`},
		{"email", `{"to":"supersecret"}`},
		{"twilio_sms", `{"accountSid":"AC","authToken":"supersecret","from":"a","to":"b"}`},
		{"ntfy", `{"topic":"a","token":"supersecret","username":"b","password":"c"}`},
		{"ntfy", `{"topic":"a","username":"supersecret"}`},
		{"ntfy", `{"topic":"../supersecret"}`},
		{"slack", `{"url":"https://example.org","supersecret":"extra"}`},
	} {
		if _, err := c.validate(tc.k, []byte(tc.raw)); err == nil || strings.Contains(err.Error(), "supersecret") {
			t.Fatal(tc.k, err)
		}
	}
}

func TestWebPush(t *testing.T) {
	for _, code := range []int{201, 404, 410, 503} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				key, err := f.s.Channels().WebPushKey(f.ctx)
				must(t, err)
				f.restart()
				again, err := f.s.Channels().WebPushKey(f.ctx)
				must(t, err)
				secret, err := f.s.d.Secrets.Secret(f.ctx, core.SecretVAPIDPrivateKey)
				must(t, err)
				if key == "" || key != again || secret == "" || key == secret {
					t.Fatal("wrong VAPID key")
				}
				var sent atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					sent.Add(1)
					b, _ := io.ReadAll(r.Body)
					if r.Method != "POST" || r.URL.Path != "/sub" || r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") != "3600" || r.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasSuffix(r.Header.Get("Authorization"), "k="+key) || len(b) != webpush.Sealed || strings.Contains(string(b), "Firstline test") {
						t.Error("invalid Web Push request")
					}
					http.Error(w, "supersecret", code)
				}))
				defer server.Close()
				priv, err := ecdh.P256().GenerateKey(rand.Reader)
				must(t, err)
				raw := fmt.Sprintf(`{"endpoint":"%s/sub","expirationTime":null,"keys":{"auth":"AAAAAAAAAAAAAAAAAAAAAA","p256dh":"%s"}}`, server.URL, base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()))
				ch := f.channel(f.u, "webpush", raw)
				want := fmt.Sprintf("%x", sha256.Sum256([]byte(server.URL+"/sub")))
				list, err := f.s.Channels().ForUser(f.ctx, f.u.ID)
				must(t, err)
				encoded, err := json.Marshal(list)
				must(t, err)
				if ch.EndpointHash != want || len(list) != 1 || list[0].EndpointHash != want || strings.Contains(string(encoded), server.URL) {
					t.Fatal(string(encoded))
				}
				err = f.s.Channels().Test(f.ctx, ch.ID)
				if (err == nil) != (code == 201) || sent.Load() != 1 {
					t.Fatal(code, err)
				}
				db, err := f.db.Channel(f.ctx, ch.ID)
				must(t, err)
				if db.Enabled != (code != 410) || strings.Contains(db.LastError, "supersecret") || !db.Enabled && !strings.Contains(db.LastError, "expired") {
					t.Fatal(code, db.LastError)
				}
			})
		})
	}
}

func TestRotaManagement(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.email(b)
		r, err := f.s.PutRota(f.ctx, domain.System, domain.Rota{Name: "Team", Slug: "team", Timezone: "Europe/London", Members: []string{f.u.ID, b.ID}, ShiftDays: 1, StartsAt: f.clk.Now()})
		must(t, err)
		p, err := f.s.PutPolicy(f.ctx, domain.System, domain.EscalationPolicy{Name: "Main", Slug: "main", Repeat: 2, IsDefault: true, Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "rota", ID: r.ID}}, WaitMinutes: 1}}})
		must(t, err)
		cover, err := f.s.AddOverride(f.ctx, domain.System, domain.RotaOverride{RotaID: r.ID, UserID: b.ID, StartsAt: f.clk.Now(), EndsAt: f.clk.Now().Add(time.Hour)})
		must(t, err)
		now, err := f.s.Now(f.ctx)
		must(t, err)
		who := now[0].Steps[0].People[0]
		if who.UserID != b.ID || *who.ViaRotaID != r.ID || who.Channels != 1 || !who.InHours || now[0].PolicyID != p.ID {
			t.Fatal(now)
		}
		must(t, f.s.DeleteOverride(f.ctx, domain.System, cover.ID))
		now, err = f.s.Now(f.ctx)
		must(t, err)
		if now[0].Steps[0].People[0].UserID != f.u.ID {
			t.Fatal(now)
		}
		must(t, f.s.DeletePolicy(f.ctx, domain.System, p.ID))
		must(t, f.s.DeleteRota(f.ctx, domain.System, r.ID))
	})
}

// It has to come the way that a page does, or it tries the wrong browser.
func TestThePasskeyLinkGoesWherePagesGo(t *testing.T) {
	each(t, func(f *fixture) {
		var got struct{ Title, URL string }
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { must(f.t, json.NewDecoder(r.Body).Decode(&got)) }))
		defer server.Close()
		f.s.d.OutboundAllow = []string{"127.0.0.1"}
		f.restart()
		ch := f.channel(f.user("Grace", domain.RoleResponder), "webhook", `{"url":"`+server.URL+`","secret":"supersecret"}`)
		must(f.t, f.s.Channels().SendPasskeyLink(f.ctx, ch.ID))
		if want := f.s.d.PublicURL.String() + "/app/me#passkeys"; got.URL != want || got.Title != "Try your passkey" {
			f.t.Errorf("%+v, not %s", got, want)
		}
	})
}
