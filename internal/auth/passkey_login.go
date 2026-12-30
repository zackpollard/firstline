package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/secretbox"
)

const passkeyName = "firstline_passkey"

// PasskeyAnswer is what a browser says when somebody has used a passkey.
type PasskeyAnswer struct {
	Key        []byte `json:"key" maxLength:"2048" doc:"The credential's ID"`
	User       []byte `json:"user" maxLength:"128" doc:"The user handle, which is the ID of the account"`
	ClientData []byte `json:"clientData" maxLength:"8192"`
	AuthData   []byte `json:"authData" maxLength:"8192"`
	Signature  []byte `json:"signature" maxLength:"2048"`
}

// question is what the login page was given. Nobody has signed in yet, and strangers mustn't be able to
// fill a table, so the browser keeps it, sealed.
type question struct {
	Challenge []byte    `json:"challenge"`
	Expires   time.Time `json:"expires"`
}

var errBadPasskey = domain.Invalid("passkey", "this passkey doesn't sign anybody in here; sign in another way, and look at the passkeys in your profile")

func (s *Service) passkeyBox(ctx context.Context) (*secretbox.Box, error) {
	key, err := s.deps.Secrets.Ensure(ctx, core.SecretPasskeys, func() (string, error) { return id.Token(""), nil })
	if err != nil {
		return nil, err
	}
	return secretbox.New(key)
}

// noToken keeps API tokens away from what's only for people, also before they've signed in.
func noToken(ctx context.Context) error {
	if p := From(ctx); p != nil && p.Token != nil {
		return domain.ErrForbidden
	}
	return nil
}

// AskWhoItIs begins to sign somebody in with a passkey, and returns the cookie that remembers it. Nobody
// has to say who they are, because the passkey knows.
func (s *Service) AskWhoItIs(ctx context.Context) (PasskeyQuestion, *http.Cookie, error) {
	if err := noToken(ctx); err != nil {
		return PasskeyQuestion{}, nil, err
	}
	site := s.site()
	if site.Origin == "" {
		return PasskeyQuestion{}, nil, noPasskeysHere()
	}
	box, err := s.passkeyBox(ctx)
	if err != nil {
		return PasskeyQuestion{}, nil, err
	}
	q := question{Challenge: make([]byte, 32), Expires: s.deps.Clock.Now().Add(askFor)}
	_, _ = rand.Read(q.Challenge) // it never fails
	sealed, err := box.SealJSON(passkeyName, q)
	if err != nil {
		return PasskeyQuestion{}, nil, err
	}
	return PasskeyQuestion{Challenge: q.Challenge, Domain: site.Domain}, s.cookie(passkeyName, sealed, askFor), nil
}

// LoginWithPasskey checks the answer to AskWhoItIs. cookies is the header of the request.
func (s *Service) LoginWithPasskey(ctx context.Context, cookies string, a PasskeyAnswer, userAgent, remoteAddr string) (*domain.User, *http.Cookie, error) {
	if err := noToken(ctx); err != nil {
		return nil, nil, err
	}
	// Apart from passwords, so that somebody guessing those keeps nobody from using a passkey.
	keys := []string{"passkey:" + clientNetwork(ctx, remoteAddr)}
	if err := s.limit.begin(ctx, keys, s.deps.Clock); err != nil {
		return nil, nil, tooMany("passkey", err)
	}
	result := unchecked
	defer func() { s.limit.finish(keys, "", s.deps.Clock.Now(), result) }()

	q, err := s.openQuestion(ctx, cookies)
	var synced bool
	if err == nil {
		synced, err = s.checkPasskey(ctx, q, a)
	}
	var u domain.User
	var cookie *http.Cookie
	if err == nil {
		// Only somebody with a valid key gets this far, and so only they leave a row.
		err = s.store.AuthTx(ctx, func(ctx context.Context) error {
			first, err := s.store.ConsumeSignIn(ctx, "passkey", id.Hash(string(q.Challenge)), q.Expires)
			if err != nil {
				return err
			}
			if !first {
				return tooLate()
			}
			k, err := s.store.PasskeyByCredential(ctx, a.Key) // it can be gone by now
			if err != nil {
				return err
			}
			if u, err = s.store.User(ctx, k.UserID); err != nil {
				return err
			}
			if u.Disabled {
				return errBadPasskey
			}
			s.used(&k, synced, userAgent)
			if err := s.store.UpdatePasskey(ctx, k); err != nil {
				return err
			}
			cookie, err = s.signIn(ctx, &u, userAgent, *k.LastUsedAt, map[string]string{"passkey": k.Name})
			return err
		})
	}
	if errors.Is(err, domain.ErrNotFound) {
		err = errBadPasskey
	}
	if _, refused := errors.AsType[*domain.InvalidError](err); refused {
		result = wrong
	}
	if err != nil {
		return nil, nil, err
	}
	result = right
	return publicUser(u), cookie, nil
}

// handheld is what the console also goes by, in web/src/lib/people/devices.ts.
var handheld = regexp.MustCompile(`iPhone|iPad|Android`)

func (s *Service) openQuestion(ctx context.Context, cookies string) (q question, err error) {
	// The request knows how to read cookies that others have set, of any form.
	cookie, err := (&http.Request{Header: http.Header{"Cookie": {cookies}}}).Cookie(s.cookieName(passkeyName))
	if err != nil {
		return q, tooLate()
	}
	box, err := s.passkeyBox(ctx)
	if err != nil {
		return q, err
	}
	if box.OpenJSON(passkeyName, cookie.Value, &q) != nil || !s.deps.Clock.Now().Before(q.Expires) {
		return q, tooLate()
	}
	return q, nil
}

func (s *Service) checkPasskey(ctx context.Context, q question, a PasskeyAnswer) (synced bool, err error) {
	site := s.site()
	k, err := s.store.PasskeyByCredential(ctx, a.Key)
	if err != nil {
		return false, err
	}
	if string(a.User) != k.UserID || k.Domain != site.Domain {
		return false, errBadPasskey
	}
	synced, err = site.Used(passkey.Key{ID: k.Credential, Public: k.PublicKey}, q.Challenge, a.ClientData, a.AuthData, a.Signature)
	if errors.Is(err, passkey.ErrSignature) {
		return false, errBadPasskey
	}
	return synced, s.refusedPasskey(err)
}
