package auth

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"golang.org/x/oauth2"

	"github.com/zackpollard/firstline/internal/domain"
)

// freshFor is how long somebody counts as having just proved who they are. Whatever lets somebody
// sign in needs that. Otherwise whoever has a stolen session could make themselves a password, or
// another account.
const freshFor = 10 * time.Minute

// fresh refuses a request from a session that's older than that. Without a request it's the command
// line, and whoever is there has the whole server anyway. A passkey that agreed to the request does as well.
func (s *Service) fresh(ctx context.Context) error {
	if ctx.Value(principalKey{}) == nil || confirmed(ctx) {
		return nil
	}
	if p := From(ctx); p == nil || !s.deps.Clock.Now().Before(p.FreshUntil) {
		return domain.ErrSignInAgain
	}
	return nil
}

// askAgain makes the provider ask for a password, or whatever it uses, also if it knows the browser.
// With a max_age, it also has to say when it last did (OpenID Connect Core, section 3.1.2.1).
var askAgain = []oauth2.AuthCodeOption{
	oauth2.SetAuthURLParam("prompt", "login"),
	oauth2.SetAuthURLParam("max_age", strconv.Itoa(int(freshFor/time.Second))),
}

// signedInAt is when the person last proved to the provider who they are. A provider that knows the
// browser lets people through without asking, so it's only known if the ID token says so.
func (s *Service) signedInAt(ctx context.Context, claims map[string]any, again bool) (time.Time, error) {
	now := s.deps.Clock.Now()
	seconds, _ := claims["auth_time"].(float64)
	if seconds <= 0 {
		if !again {
			return time.Time{}, nil
		}
		// It was told to ask, and there's no way to find out whether it did.
		s.deps.Log.WarnContext(ctx, "the sign-in provider left out auth_time, so this sign-in counts as a new one without proof")
		return now, nil
	}
	if seconds >= float64(now.Unix()) {
		return now, nil // whatever its clock says
	}
	at := time.Unix(int64(seconds), 0).UTC()
	if again && now.Sub(at) >= freshFor {
		return at, fmt.Errorf("it was told to ask, and last did so at %s", at.Format(time.RFC3339))
	}
	return at, nil
}
