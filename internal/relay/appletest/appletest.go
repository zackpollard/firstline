// Package appletest stands in for Apple's push service. It's as strict about a request as Apple's
// documentation, because the real one can only be asked with a developer's account.
package appletest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	Team  = "TEAM123456"
	KeyID = "KEY1234567"
	App   = "org.example.firstline"
)

// Notification is what an iPhone gets.
type Notification struct {
	Token   string
	Header  http.Header
	Payload []byte
}

type Apple struct {
	*httptest.Server
	// Key is the file that Apple gives a developer.
	Key string
	// Now is the time by which it judges a token.
	Now func() time.Time

	public *ecdsa.PublicKey
	mu     sync.Mutex
	got    []Notification
	tokens map[string]bool
	status int
	reason string
}

func New() *Apple {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	a := &Apple{Key: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})), Now: time.Now, public: &key.PublicKey, tokens: map[string]bool{}}
	a.Server = httptest.NewUnstartedServer(http.HandlerFunc(a.serve))
	a.EnableHTTP2 = true
	a.StartTLS()
	return a
}

// Says makes it answer this from now on. Zero is what it does by itself.
func (a *Apple) Says(status int, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status, a.reason = status, reason
}

// Got are the notifications that went to phones.
func (a *Apple) Got() []Notification {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Notification(nil), a.got...)
}

// Tokens is how many different sign-ins it has seen. It refuses a new one within 20 minutes.
func (a *Apple) Tokens() int { a.mu.Lock(); defer a.mu.Unlock(); return len(a.tokens) }

func (a *Apple) serve(w http.ResponseWriter, r *http.Request) {
	payload, _ := io.ReadAll(r.Body)
	token := strings.TrimPrefix(r.URL.Path, "/3/device/")
	status, reason := a.judge(r, token, payload)
	a.mu.Lock()
	defer a.mu.Unlock()
	if status == http.StatusOK && a.status != 0 {
		status, reason = a.status, a.reason
	}
	w.Header().Set("apns-id", "00000000-0000-0000-0000-000000000000")
	if status == http.StatusOK {
		a.got = append(a.got, Notification{token, r.Header, payload})
		return
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason})
}

func (a *Apple) judge(r *http.Request, token string, payload []byte) (int, string) {
	var v struct {
		APS struct {
			Alert, Sound any
			Level        string `json:"interruption-level"`
		} `json:"aps"`
	}
	h := r.Header
	expires, err := strconv.ParseInt(h.Get("apns-expiration"), 10, 64)
	switch {
	case r.ProtoMajor != 2:
		return http.StatusHTTPVersionNotSupported, "Apple only speaks HTTP/2"
	case r.Method != http.MethodPost:
		return http.StatusMethodNotAllowed, "MethodNotAllowed"
	case !strings.HasPrefix(r.URL.Path, "/3/device/") || strings.Contains(token, "/"):
		return http.StatusNotFound, "BadPath"
	case !a.signed(h.Get("authorization")):
		return http.StatusForbidden, "InvalidProviderToken"
	case h.Get("apns-topic") != App:
		return http.StatusBadRequest, "BadTopic"
	case h.Get("apns-push-type") != "alert":
		return http.StatusBadRequest, "InvalidPushType"
	case h.Get("apns-priority") != "10" && h.Get("apns-priority") != "5":
		return http.StatusBadRequest, "BadPriority"
	case err != nil || expires != 0 && expires < a.Now().Unix():
		return http.StatusBadRequest, "BadExpirationDate"
	case len(payload) == 0:
		return http.StatusBadRequest, "PayloadEmpty"
	case len(payload) > 4096:
		return http.StatusRequestEntityTooLarge, "PayloadTooLarge"
	case json.Unmarshal(payload, &v) != nil || v.APS.Alert == nil:
		return http.StatusBadRequest, "BadMessageId"
	case strings.Trim(token, "0") == "":
		return http.StatusBadRequest, "BadDeviceToken"
	}
	return http.StatusOK, ""
}

func (a *Apple) signed(header string) bool {
	text, ok := strings.CutPrefix(header, "bearer ")
	t, err := jwt.Parse(text, func(t *jwt.Token) (any, error) { return a.public, nil },
		jwt.WithValidMethods([]string{"ES256"}), jwt.WithIssuer(Team), jwt.WithoutClaimsValidation())
	if !ok || err != nil || t.Header["kid"] != KeyID {
		return false
	}
	issued, err := t.Claims.GetIssuedAt()
	issuer, _ := t.Claims.GetIssuer()
	if err != nil || issued == nil || issuer != Team || a.Now().Sub(issued.Time) > time.Hour || issued.After(a.Now().Add(time.Minute)) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens[text] = true
	return true
}
