package relay

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/zackpollard/firstline/internal/clock"
)

const (
	production = "https://api.push.apple.com"
	sandbox    = "https://api.sandbox.push.apple.com"
	// Apple refuses a token that's older than an hour, and one that's renewed within 20 minutes.
	tokenLasts = 40 * time.Minute
)

// apple sends notifications to iPhones through Apple's push service.
type apple struct {
	client              *http.Client
	production, sandbox string
	clock               clock.Clock
	key                 *ecdsa.PrivateKey
	keyID, team, app    string

	mu     sync.Mutex
	token  string
	signed time.Time
}

func readKey(text string) (*ecdsa.PrivateKey, error) {
	wrong := errors.New("FIRSTLINE_RELAY_APPLE_KEY must be the .p8 file from Apple, from its BEGIN line to its END line")
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, wrong
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok {
		return nil, wrong
	}
	return key, nil
}

func (a *apple) bearer() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.clock.Now()
	// A clock that was put back would keep a token from the future, which Apple refuses.
	if age := now.Sub(a.signed); a.token != "" && age >= 0 && age < tokenLasts {
		return a.token, nil
	}
	t := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": a.team, "iat": now.Unix()})
	t.Header["kid"] = a.keyID
	signed, err := t.SignedString(a.key)
	if err != nil {
		return "", errors.New("could not sign in to Apple with this key")
	}
	a.token, a.signed = signed, now
	return signed, nil
}

// refusal is Apple's own word for what's wrong, such as BadDeviceToken.
type refusal struct {
	status int
	reason string
}

func (r refusal) Error() string { return fmt.Sprintf("Apple said %d %s", r.status, r.reason) }

// send hands one notification to Apple. An error that isn't a refusal means that Apple didn't answer.
func (a *apple) send(ctx context.Context, to phone, payload []byte, until time.Time) error {
	host := a.production
	if to.Sandbox {
		host = a.sandbox
	}
	bearer, err := a.bearer()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+to.Token, bytes.NewReader(payload))
	if err != nil {
		return errors.New("could not ask Apple")
	}
	expires := "0" // it isn't kept for a phone that's off
	if !until.IsZero() {
		expires = strconv.FormatInt(until.Unix(), 10)
	}
	for name, value := range map[string]string{"authorization": "bearer " + bearer, "apns-topic": a.app, "apns-push-type": "alert", "apns-priority": "10", "apns-expiration": expires} {
		req.Header.Set(name, value)
	}
	res, err := a.client.Do(req)
	if err != nil {
		return errors.New("Apple didn't answer") //nolint:staticcheck // it's a name. The original error holds the phone's token.
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	var answer struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&answer) // the status says enough without it
	if !known[answer.Reason] {
		answer.Reason = "something else"
	}
	return refusal{res.StatusCode, answer.Reason}
}

// badToken is Apple's word for a token that no phone has.
const badToken = "BadDeviceToken"

// known are the reasons in Apple's documentation that matter here. Only those are logged.
var known = map[string]bool{
	badToken: true, "DeviceTokenNotForTopic": true, "Unregistered": true, "ExpiredToken": true,
	"InvalidProviderToken": true, "ExpiredProviderToken": true, "MissingProviderToken": true, "TopicDisallowed": true, "BadTopic": true, "Forbidden": true, "BadCertificateEnvironment": true, "BadEnvironmentKeyIdInToken": true,
	"PayloadTooLarge": true, "TooManyRequests": true, "TooManyProviderTokenUpdates": true,
	"InternalServerError": true, "ServiceUnavailable": true, "Shutdown": true, "IdleTimeout": true,
}
