package paging

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	// appVersion is that of docs/apps.md, which says what an app and a server can count on.
	appVersion = 1
	pairTime   = 10 * time.Minute
	// arrival is how long a device that says when something arrives has for it. It takes a second or two.
	arrival = time.Minute

	kindPush domain.ChannelKind = "webpush"
)

// StartPairing returns what somebody shows an app, which can use it once.
func (c *Channels) StartPairing(ctx context.Context, userID string) (*core.Pairing, error) {
	server := c.s.d.PublicURL
	// A developer's emulator can reach their own computer, and nothing else goes without encryption.
	if server.Scheme != "https" && server.Hostname() != "localhost" {
		return nil, domain.Conflict("The app only talks to Firstline over HTTPS. Set FIRSTLINE_PUBLIC_URL to an https:// address first.")
	}
	code, expires := id.Token("pair_"), c.s.d.Clock.Now().Add(pairTime)
	if err := c.s.d.Store.StartPairing(ctx, id.Hash(code), userID, expires); err != nil {
		return nil, err
	}
	link := "firstline://pair?" + url.Values{"v": {strconv.Itoa(appVersion)}, "server": {server.String()}, "code": {code}}.Encode()
	return &core.Pairing{Link: link, ExpiresAt: expires}, nil
}

// CancelPairing makes the code that this person shows useless.
func (c *Channels) CancelPairing(ctx context.Context, userID string) error {
	return c.s.d.Store.CancelPairing(ctx, userID)
}

// app is what an app says about itself. A field that's missing stays as it was.
type app struct {
	V            int             `json:"v"`
	Code         string          `json:"code"`
	Name         string          `json:"name"`
	Platform     string          `json:"platform"`
	Version      string          `json:"version"`
	Subscription json.RawMessage `json:"subscription"`
}

func (a app) describe(d *domain.Device) {
	if a.V > 0 {
		d.Speaks = a.V
	}
	if a.Platform == "android" || a.Platform == "ios" {
		d.Platform = a.Platform
	}
	if a.Version != "" {
		d.Version = short(a.Version, 32)
	}
}

func short(text string, longest int) string {
	line := []rune(strings.TrimSpace(channels.Headline(text)))
	return string(line[:min(len(line), longest)])
}

// pair makes the app a channel of whoever showed the code. The answer has the key that the app looks
// after that channel with. If there's no answer, the code can be used again.
func (c *Channels) pair(ctx context.Context, a app) (answer map[string]any, err error) {
	summary, err := c.pushAddress(a.Subscription)
	if err != nil {
		return nil, err
	}
	var ch domain.Channel
	key := id.Token("dev_")
	hash := id.Hash(key)
	err = c.s.d.Store.Tx(ctx, func(ctx context.Context) error {
		owner, err := c.s.d.Store.TakePairing(ctx, id.Hash(a.Code))
		if errors.Is(err, domain.ErrNotFound) {
			return errCode
		}
		if err != nil {
			return err
		}
		user, err := c.s.d.Store.User(ctx, owner)
		if err != nil {
			return err
		}
		if user.Disabled {
			return errCode
		}
		return c.s.edit(ctx, domain.UserActor(owner), "channel", "pair", &ch.ID, &ch.Name, func(ctx context.Context) error {
			mine, err := c.s.d.Store.Channels(ctx, owner)
			if err != nil {
				return err
			}
			// A phone that never got its answer comes again. Two channels would page it twice.
			known := slices.IndexFunc(mine, func(old domain.Channel) bool {
				return old.Kind == kindPush && !old.Managed && c.leadsTo(old) == address(a.Subscription)
			})
			if known >= 0 {
				ch, err = c.move(ctx, mine[known], a.Subscription, true)
			} else {
				ch = domain.Channel{ID: id.New("chn"), UserID: owner, Kind: kindPush, Name: cmp.Or(short(a.Name, 64), "Phone"), Summary: summary, Position: len(mine), Enabled: true}
				ch.ConfigEnc = integration.Seal(c.s.d.Box, "channel/"+ch.ID, "", string(a.Subscription))
				err = c.s.d.Store.PutChannel(ctx, &ch)
			}
			if err != nil {
				return err
			}
			d := domain.Device{ChannelID: ch.ID, KeyHash: &hash, Phone: true}
			a.describe(&d)
			if err := c.s.d.Store.PutDevice(ctx, d); err != nil {
				return err
			}
			if answer, err = c.deviceStatus(ctx, ch.ID); err != nil {
				return err
			}
			answer["key"] = key
			return c.s.d.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", nil)
		})
	})
	return answer, err
}

// pushAddress checks where an app wants its messages. Only a server without encryption, on a
// developer's own computer, takes an address without it.
func (c *Channels) pushAddress(subscription json.RawMessage) (summary string, err error) {
	summary, err = c.validate(kindPush, subscription)
	if err == nil && c.s.d.PublicURL.Scheme == "https" && !strings.HasPrefix(address(subscription), "https://") {
		err = domain.Invalid("endpoint", "the push address has to begin with https://")
	}
	return summary, err
}

func address(subscription json.RawMessage) string {
	var sub webpush.Subscription
	_ = json.Unmarshal(subscription, &sub) // it was validated
	return sub.Endpoint
}

func (c *Channels) leadsTo(ch domain.Channel) string {
	raw, err := c.s.d.Box.Open("channel/"+ch.ID, ch.ConfigEnc)
	if err != nil {
		return ""
	}
	return address(json.RawMessage(raw))
}

func (c *Channels) move(ctx context.Context, ch domain.Channel, subscription json.RawMessage, enabled bool) (domain.Channel, error) {
	config := integration.Seal(c.s.d.Box, "channel/"+ch.ID, ch.ConfigEnc, string(subscription))
	moved, err := c.s.d.Store.MoveChannel(ctx, ch, config, enabled)
	if err == nil && !moved {
		err = domain.Conflict("Somebody changed this channel at the same moment. Try again.")
	}
	ch.ConfigEnc, ch.Enabled, ch.LastError = config, enabled, ""
	return ch, err
}

// tell saves what an app says about itself, and its new push address if it has one.
func (c *Channels) tell(ctx context.Context, d domain.Device, a app) error {
	return c.s.d.Store.Tx(ctx, func(ctx context.Context) error {
		a.describe(&d)
		if err := c.still(ctx, d); err != nil {
			return err
		}
		if len(a.Subscription) == 0 {
			return nil
		}
		if _, err := c.pushAddress(a.Subscription); err != nil {
			return err
		}
		ch, err := c.s.d.Store.Channel(ctx, d.ChannelID)
		if err != nil {
			return err
		}
		if d, err = c.s.d.Store.Device(ctx, ch.ID); err != nil {
			return err
		}
		// Only what Firstline switched off itself comes back on. Its owner may have had a reason.
		on := ch.Enabled || d.Expired
		if c.leadsTo(ch) == address(a.Subscription) && ch.Enabled == on {
			return nil
		}
		// Each change is in the audit log, where too many would hide everything else.
		if !c.s.moved.Allow(c.s.d.Clock.Now(), ch.ID, moveLimit) {
			return errMoves
		}
		return c.s.edit(ctx, domain.UserActor(ch.UserID), "channel", "move", &ch.ID, &ch.Name, func(ctx context.Context) error {
			if _, err := c.move(ctx, ch, a.Subscription, on); err != nil {
				return err
			}
			return c.s.d.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", nil)
		})
	})
}

// still saves what's known of an app, and refuses one whose key was replaced since it was looked up.
// It comes first in a transaction, and nobody else can change the device until that's over.
func (c *Channels) still(ctx context.Context, d domain.Device) error {
	ok, err := c.s.d.Store.DescribeDevice(ctx, d)
	if err == nil && !ok {
		err = errUnpaired
	}
	return err
}

// addressed adds what only a device can use: where it says that the message arrived. It returns
// whether not saying so would mean something.
func (s *Service) addressed(ctx context.Context, ch domain.Channel, token string, m *channels.Message) (counts bool) {
	if e, _ := channels.Providers.Lookup(string(ch.Kind)); !e.Has("subscription") {
		return false
	}
	m.SentAt, m.ArrivedURL = s.d.Clock.Now(), s.d.PublicURL.JoinPath("ack", token, "arrived").String()
	device, err := s.d.Store.Device(ctx, ch.ID)
	if err != nil {
		// The page still goes out, and the next step waits as long as it always did.
		s.d.Log.Warn("Could not look up a device", "error", err)
		return false
	}
	m.Reports = device.ArrivedAt != nil
	return m.Reports && device.Phone
}

const testToken = "test."

// testToken is for a message that isn't about a page. All it's good for is to say that this
// channel's device got something. Every message has another one, because a phone shows the same
// message only once.
func (s *Service) testToken(channelID string) string {
	return s.signed(testToken + channelID + "." + id.Token(""))
}

func (s *Service) signed(test string) string { return test + "." + s.token(test) }

func (s *Service) arrivedHandler(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Access-Control-Allow-Origin", "*") // as for the link itself
	// Browsers on phones say so in what they call themselves. Tablets and computers don't.
	phone := strings.Contains(r.UserAgent(), "Mobile")
	if err := s.arrived(r.Context(), r.PathValue("token"), phone); err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			s.d.Log.Error("Could not record that a page arrived", "error", err)
		}
		ackError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// arrived takes a device's word that it showed a message.
func (s *Service) arrived(ctx context.Context, token string, phone bool) error {
	now := s.d.Clock.Now()
	if rest, ok := strings.CutPrefix(token, testToken); ok {
		test := token[:max(strings.LastIndex(token, "."), 0)]
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.signed(test))) != 1 {
			return domain.ErrNotFound
		}
		channelID, _, _ := strings.Cut(rest, ".")
		if _, err := s.d.Store.Channel(ctx, channelID); err != nil {
			return err
		}
		return s.d.Store.DeviceArrived(ctx, channelID, phone, now)
	}
	d, err := s.d.Store.DeliveryByAckHash(ctx, id.Hash(token))
	if err != nil || d.ArrivedAt != nil {
		return err
	}
	p, err := s.d.Store.PageState(ctx, d.PageID)
	if err != nil {
		return err
	}
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if _, err := s.d.Store.LockPagingIncident(ctx, p.IncidentID); err != nil {
			return err
		}
		first, err := s.d.Store.PageArrived(ctx, d.ID, now)
		if err != nil || !first {
			return err
		}
		if d.ChannelID != nil {
			if err := s.d.Store.DeviceArrived(ctx, *d.ChannelID, phone, now); err != nil {
				return err
			}
		}
		p, err := s.d.Store.PageState(ctx, d.PageID)
		if err != nil {
			return err
		}
		if current(p, d) && p.NextAt != nil {
			// The next step was to come early without this report. The tick works out when it's due now.
			waiting := p
			waiting.NextAt = nil
			if err := s.d.Store.SavePage(ctx, p, waiting); err != nil {
				return err
			}
		}
		return s.changed(ctx, p)
	})
}

// ackAnswer is for an app, which shows what became of the page in its own words.
func (s *Service) ackAnswer(w http.ResponseWriter, p domain.Page, room, name string, err error) {
	_, moved := errors.AsType[movedError](err)
	switch {
	case moved: // deviceProblem says where it went
	case errors.Is(err, domain.ErrConflict):
		err = errEnded
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrForbidden):
		err = errLink
	}
	v := map[string]any{"v": appVersion, "status": "waiting", "title": p.Title, "url": room}
	if p.Status == domain.PageAcked {
		v["status"], v["by"] = "acknowledged", name
	}
	s.answer(w, http.StatusOK, v, err)
}

// DeviceHandler is what the apps use. docs/apps.md describes all of it.
func (s *Service) DeviceHandler() http.Handler {
	c := s.Channels()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /device/server", func(w http.ResponseWriter, r *http.Request) {
		key, err := c.WebPushKey(r.Context())
		s.answer(w, http.StatusOK, map[string]any{"v": appVersion, "pushKey": key}, err)
	})
	mux.HandleFunc("POST /device/pair", func(w http.ResponseWriter, r *http.Request) {
		var a app
		var status map[string]any
		err := read(w, r, &a)
		if err == nil {
			status, err = c.pair(r.Context(), a)
		}
		if errors.Is(err, errCode) && !s.asked.Allow(s.d.Clock.Now(), s.client(r), guessLimit) {
			err = errTooMany
		}
		s.answer(w, http.StatusCreated, status, err)
	})
	// signedIn is for everything that needs the key from pairing.
	signedIn := func(do func(*http.Request, http.ResponseWriter, domain.Device) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			var d domain.Device
			err := domain.ErrNotFound
			if ok {
				d, err = s.d.Store.DeviceByKey(r.Context(), id.Hash(key))
			}
			if errors.Is(err, domain.ErrNotFound) {
				err = errUnpaired
				if !s.asked.Allow(s.d.Clock.Now(), s.client(r), guessLimit) {
					err = errTooMany
				}
			}
			var v any
			if err == nil {
				v, err = do(r, w, d)
			}
			s.answer(w, http.StatusOK, v, err)
		}
	}
	mux.HandleFunc("GET /device/channel", signedIn(func(r *http.Request, _ http.ResponseWriter, d domain.Device) (any, error) {
		return c.deviceStatus(r.Context(), d.ChannelID)
	}))
	mux.HandleFunc("PUT /device/channel", signedIn(func(r *http.Request, w http.ResponseWriter, d domain.Device) (any, error) {
		var a app
		if err := read(w, r, &a); err != nil {
			return nil, err
		}
		if err := c.tell(r.Context(), d, a); err != nil {
			return nil, err
		}
		return c.deviceStatus(r.Context(), d.ChannelID)
	}))
	mux.HandleFunc("DELETE /device/channel", signedIn(func(r *http.Request, _ http.ResponseWriter, d domain.Device) (any, error) {
		return struct{}{}, s.d.Store.Tx(r.Context(), func(ctx context.Context) error {
			if err := c.still(ctx, d); err != nil {
				return err
			}
			ch, err := s.d.Store.Channel(ctx, d.ChannelID)
			if err != nil {
				return err
			}
			if err := c.Delete(ctx, domain.UserActor(ch.UserID), ch.ID); err != nil {
				return err
			}
			return s.d.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", nil)
		})
	}))
	mux.HandleFunc("POST /device/test", signedIn(func(r *http.Request, _ http.ResponseWriter, d domain.Device) (any, error) {
		if !s.asked.Allow(s.d.Clock.Now(), "test "+d.ChannelID, testLimit) {
			return nil, errTooMany
		}
		if err := c.Test(r.Context(), d.ChannelID); err != nil {
			return nil, fmt.Errorf("%w: %w", errPush, err)
		}
		return c.deviceStatus(r.Context(), d.ChannelID)
	}))
	return mux
}

// deviceStatus is all that an app gets to know: how its own channel is, and whose it is.
func (c *Channels) deviceStatus(ctx context.Context, channelID string) (map[string]any, error) {
	ch, err := c.s.d.Store.Channel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	owner, err := c.s.d.Store.User(ctx, ch.UserID)
	if err != nil {
		return nil, err
	}
	key, err := c.WebPushKey(ctx)
	return map[string]any{
		"v": appVersion, "name": ch.Name, "owner": nameOf(owner), "pushKey": key, "endpointHash": id.Hash(c.leadsTo(ch)),
		"enabled": ch.Enabled && !owner.Disabled, "urgentOnly": ch.UrgentOnly, "problem": ch.LastError,
	}, err
}

const (
	// guessLimit is how often a network can come with a code or a key that doesn't exist, in a minute.
	guessLimit = 30
	testLimit  = 10
	// moveLimit is how many new addresses a phone can have in an hour. It needs one a month.
	moveLimit = 20
)

var (
	errCode     = errors.New("no such pairing code")
	errUnpaired = errors.New("no such device key")
	errTooMany  = errors.New("too many requests")
	errMoves    = errors.New("too many push addresses")
	errBody     = errors.New("it isn't JSON of the form in docs/apps.md")
	errPush     = errors.New("the test couldn't be sent")
	errEnded    = errors.New("the page has ended")
	errLink     = errors.New("no such link")
)

func (s *Service) client(r *http.Request) string {
	if s.d.Client == nil {
		return r.RemoteAddr
	}
	return s.d.Client(r)
}

func read(w http.ResponseWriter, r *http.Request, into any) error {
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(into) != nil {
		return errBody
	}
	return nil
}

// answer writes JSON, or an error with a word for the app and a sentence for whoever holds it.
func (s *Service) answer(w http.ResponseWriter, status int, v any, err error) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "application/json")
	if err != nil {
		p := deviceProblem(err)
		if p.Status == http.StatusInternalServerError {
			s.d.Log.Error("Could not answer an app", "error", err)
		}
		if p.Status == http.StatusTooManyRequests {
			h.Set("Retry-After", "60")
			if errors.Is(err, errMoves) {
				h.Set("Retry-After", "3600")
			}
		}
		status, v = p.Status, p
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the app may have hung up
}

type appProblem struct {
	Status  int    `json:"-"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

func deviceProblem(err error) appProblem {
	reason := err.Error()
	if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
		reason = invalid.Message
	}
	if moved, ok := errors.AsType[movedError](err); ok {
		return appProblem{http.StatusGone, "ended", fmt.Sprintf("The incident was merged into #%d, so nothing was acknowledged here. Open Firstline to see where it stands.", moved.number)}
	}
	switch {
	case errors.Is(err, errCode):
		return appProblem{http.StatusForbidden, "code", "This code has expired or was used already. Show a new one in Firstline."}
	case errors.Is(err, errUnpaired), errors.Is(err, domain.ErrNotFound):
		return appProblem{http.StatusUnauthorized, "unpaired", "This phone isn't paired with Firstline any more. Show a new code there to pair it again."}
	case errors.Is(err, errTooMany):
		return appProblem{http.StatusTooManyRequests, "too_many", "That was too often. Try again in a minute."}
	case errors.Is(err, errMoves):
		return appProblem{http.StatusTooManyRequests, "too_many", "This phone has had too many new push addresses. Try again in an hour."}
	case errors.Is(err, errEnded):
		return appProblem{http.StatusGone, "ended", "This page has ended, so nothing was acknowledged: the incident was resolved, or a newer page replaced it."}
	case errors.Is(err, errLink):
		return appProblem{http.StatusNotFound, "unknown", "This page can't be acknowledged from here. Open Firstline to do it."}
	case errors.Is(err, errPush):
		return appProblem{http.StatusBadGateway, "push", "The test didn't go out: " + reason + "."}
	case errors.Is(err, domain.ErrConflict):
		return appProblem{http.StatusConflict, "conflict", reason}
	case errors.Is(err, errBody), reason != err.Error():
		return appProblem{http.StatusBadRequest, "invalid", "Firstline couldn't use what the app sent: " + reason + "."}
	}
	return appProblem{http.StatusInternalServerError, "server", "Firstline couldn't do that just now. Try again."}
}
