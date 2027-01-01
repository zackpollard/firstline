// Package relay brings pages to iPhones. Only the developer of an app can send through Apple, so
// one of these stands between any number of Firstline servers and Apple. It keeps nothing: the address
// it gives a phone holds all it needs to know, sealed. docs/apps.md describes how it's used.
package relay

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/limit"
	"github.com/zackpollard/firstline/internal/secretbox"
)

const (
	// Apple takes no more than this for one notification.
	longestPayload = 4096

	// A phone gets so many messages from one server in a day. Those with high urgency, as every page has, have
	// a number of their own that nothing else can use up. It's one every 17 seconds all day long.
	ordinaryADay = 500
	urgentADay   = 5000
	// registrations is how many addresses one network can ask for in an hour.
	registrations = 60
)

// phone is what an address holds.
type phone struct {
	Token string `json:"t"`
	// Server is the public key of the only server that may use the address.
	Server string `json:"k"`
	// Critical is set while the phone lets the app play through silent mode.
	Critical bool `json:"c,omitempty"`
	// Sandbox is for an app that was installed from a developer's computer.
	Sandbox bool `json:"s,omitempty"`
}

type Relay struct {
	url    *url.URL
	box    *secretbox.Box
	apple  *apple
	clock  clock.Clock
	log    *slog.Logger
	client func(*http.Request) string
	health health

	today, asked limit.Counter
	// nobody are the tokens that Apple has called wrong today. It hangs up on a relay that goes on asking for such
	// phones, and with it on everybody's pages. Anybody can register one.
	nobody limit.Counter
}

const sealedFor = "relay address"

// A sealed value is base64, of which an address can't hold every character.
var (
	toPath   = strings.NewReplacer("+", "-", "/", "_")
	fromPath = strings.NewReplacer("-", "+", "_", "/")
)

func (r *Relay) address(p phone) (string, error) {
	sealed, err := r.box.SealJSON(sealedFor, p)
	return r.url.JoinPath("p", toPath.Replace(sealed)).String(), err
}

func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /register", r.register)
	mux.HandleFunc("POST /p/{address}", r.push)
	mux.HandleFunc("GET /healthz", r.healthz)
	return mux
}

type problem struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // whoever asked may have hung up
}

// register gives a phone the address that it hands to its Firstline.
func (r *Relay) register(w http.ResponseWriter, q *http.Request) {
	if !r.asked.Allow(r.clock.Now(), r.client(q), registrations) {
		r.later(w, r.asked.Left(r.clock.Now()), "That was too often. Try again later.")
		return
	}
	var in struct {
		Token    string `json:"token"`
		Key      string `json:"key"`
		Critical bool   `json:"critical"`
		Sandbox  bool   `json:"sandbox"`
	}
	invalid := func(what string) {
		answer(w, http.StatusBadRequest, problem{"invalid", "The relay couldn't use what the app sent: " + what + "."})
	}
	if json.NewDecoder(http.MaxBytesReader(w, q.Body, 4<<10)).Decode(&in) != nil {
		invalid("it isn't JSON of the form in docs/apps.md")
		return
	}
	// Apple says not to count on how long a token is.
	if raw, err := hex.DecodeString(in.Token); err != nil || len(raw) < 8 || len(raw) > 256 {
		invalid("token must be the device token in hexadecimal")
		return
	}
	if _, err := publicKey(in.Key); err != nil {
		invalid("key must be the pushKey of the server")
		return
	}
	address, err := r.address(phone{Token: strings.ToLower(in.Token), Server: strings.TrimRight(in.Key, "="), Critical: in.Critical, Sandbox: in.Sandbox})
	if err != nil {
		answer(w, http.StatusInternalServerError, problem{"server", "The relay couldn't do that just now. Try again."})
		return
	}
	answer(w, http.StatusCreated, map[string]any{"v": 1, "endpoint": address})
}

func (r *Relay) later(w http.ResponseWriter, wait time.Duration, message string) {
	w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
	answer(w, http.StatusTooManyRequests, problem{"too_many", message})
}

// push takes a message for a phone, the way every push service for browsers does (RFC 8030).
func (r *Relay) push(w http.ResponseWriter, q *http.Request) {
	var to phone
	if r.box.OpenJSON(sealedFor, fromPath.Replace(q.PathValue("address")), &to) != nil {
		// Not a 404, because a server gives up a phone for that. With the wrong secret this would
		// switch off every phone there is.
		answer(w, http.StatusForbidden, problem{"address", "This address isn't from this relay, or its secret has changed since."})
		return
	}
	now := r.clock.Now()
	if !signedBy(q.Header.Get("Authorization"), to.Server, r.url.Scheme+"://"+r.url.Host, now) {
		answer(w, http.StatusForbidden, problem{"signature", "This address belongs to another server."})
		return
	}
	urgent := q.Header.Get("Urgency") == "high"
	body, err := io.ReadAll(http.MaxBytesReader(w, q.Body, longestPayload))
	payload := wrap(body, urgent && to.Critical)
	if _, tooLong := errors.AsType[*http.MaxBytesError](err); tooLong || len(payload) > longestPayload {
		answer(w, http.StatusRequestEntityTooLarge, problem{"too_large", "Apple doesn't take a message this long."})
		return
	}
	unknown := id.Hash(to.Token + strconv.FormatBool(to.Sandbox))
	if r.nobody.Seen(now, unknown) {
		r.passOn(w, refusal{http.StatusBadRequest, badToken})
		return
	}
	seconds, notNumber := strconv.Atoi(q.Header.Get("TTL"))
	if err != nil || notNumber != nil || seconds < 0 || q.Header.Get("Content-Encoding") != "aes128gcm" {
		answer(w, http.StatusBadRequest, problem{"invalid", "A message needs a TTL and has to be sealed with aes128gcm."})
		return
	}
	count, most := "ordinary ", ordinaryADay
	if urgent {
		count, most = "urgent ", urgentADay
	}
	// A new address for the same phone doesn't begin to count again.
	who := id.Hash(to.Token + to.Server)
	if !r.today.Allow(now, count+who, most) {
		r.later(w, r.today.Left(now), "This phone has had too many messages from this server today.")
		return
	}
	var until time.Time
	if seconds > 0 {
		until = now.Add(time.Duration(min(seconds, 28*24*3600)) * time.Second)
	}
	// A server that hangs up doesn't stop a page that's halfway to Apple. If it hung up because Apple
	// doesn't answer, that has to be known here.
	err = r.apple.send(context.WithoutCancel(q.Context()), to, payload, until)
	if !to.Sandbox { // that's another place, where a key for production alone isn't welcome
		r.health.saw(err, now)
	}
	if said, _ := errors.AsType[refusal](err); said.reason == badToken {
		r.nobody.Allow(now, unknown, 0)
	}
	if err != nil {
		r.log.Warn("A message didn't get through to a phone", "phone", who[:12], "problem", err)
	}
	r.passOn(w, err)
}

// passOn tells the server what Apple said, in the terms of a push service.
func (r *Relay) passOn(w http.ResponseWriter, err error) {
	if err == nil {
		w.WriteHeader(http.StatusCreated)
		return
	}
	said, ok := errors.AsType[refusal](err)
	switch {
	case !ok, said.status >= 500:
		answer(w, http.StatusServiceUnavailable, problem{"apple", "Apple didn't take the message. Try again."})
	case said.status == http.StatusGone, said.reason == badToken:
		answer(w, http.StatusGone, problem{"gone", "The app was removed from this phone, or the phone has a new token."})
	case said.reason == "DeviceTokenNotForTopic":
		answer(w, http.StatusForbidden, problem{"app", "This phone has another app than the one this relay is for."})
	case said.status == http.StatusRequestEntityTooLarge:
		answer(w, http.StatusRequestEntityTooLarge, problem{"too_large", "Apple doesn't take a message this long."})
	case said.status == http.StatusTooManyRequests && said.reason == "TooManyRequests":
		r.later(w, time.Minute, "Apple has had too many messages for this phone.")
	default:
		answer(w, http.StatusBadGateway, problem{"relay", "Apple refuses this relay. Whoever runs it has to look at its log."})
	}
}

// wrap is what Apple gets. The phone replaces the text once it has unsealed the message. When it
// can't, this is what it shows, so it has to be as loud as a page.
func wrap(sealed []byte, critical bool) []byte {
	aps := map[string]any{
		"alert":              map[string]string{"title": "Firstline needs you", "body": "Open it to see why."},
		"mutable-content":    1,
		"interruption-level": "time-sensitive",
		"sound":              "page.caf",
	}
	if critical {
		aps["interruption-level"], aps["sound"] = "critical", map[string]any{"critical": 1, "name": "page.caf", "volume": 1}
	}
	b, err := json.Marshal(map[string]any{"aps": aps, "firstline": map[string]any{"v": 1, "sealed": base64.RawURLEncoding.EncodeToString(sealed)}})
	if err != nil {
		panic(err) // strings and numbers always encode
	}
	return b
}

func publicKey(text string) (*ecdsa.PublicKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(text, "="))
	if err != nil {
		return nil, err
	}
	return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
}

// signedBy checks a signature by RFC 8292: it has to be from the server that the phone was paired
// with, for this relay, and for no longer than a day. The key that comes with it proves nothing.
func signedBy(header, server, audience string, now time.Time) bool {
	scheme, rest, _ := strings.Cut(header, " ")
	parts := map[string]string{}
	for part := range strings.SplitSeq(rest, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		parts[name] = value
	}
	key, err := publicKey(server)
	if err != nil || !strings.EqualFold(scheme, "vapid") {
		return false
	}
	var claims jwt.RegisteredClaims
	_, err = jwt.ParseWithClaims(parts["t"], &claims, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{"ES256"}), jwt.WithAudience(audience), jwt.WithExpirationRequired(), jwt.WithLeeway(time.Minute),
		jwt.WithTimeFunc(func() time.Time { return now }))
	return err == nil && claims.ExpiresAt.Sub(now) <= 24*time.Hour+time.Minute
}
