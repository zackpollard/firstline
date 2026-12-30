package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/words"
)

// PasskeyHeader has what a passkey signed, on the request that it was asked for.
const PasskeyHeader = "Firstline-Passkey"

// longestAnswer leaves room for a key of a kind that nobody has seen yet. The usual ones take 1 kB.
const longestAnswer = 32 << 10

// PasskeyAsk is a question that a page puts to somebody's passkey, because the request it just sent needs it.
type PasskeyAsk struct {
	ID        string   `json:"id" doc:"Goes back with the answer"`
	Challenge []byte   `json:"challenge"`
	Domain    string   `json:"domain" doc:"The relying party ID"`
	Keys      [][]byte `json:"keys" doc:"The passkeys that can answer"`
	Action    string   `json:"action" doc:"What they'd agree to, apart from what they entered themselves"`
	Why       string   `json:"why,omitempty" doc:"Why the answer that came along didn't do"`
}

// signedRequest is the header's content, in base64url.
type signedRequest struct {
	ID         string `json:"id"`
	Key        []byte `json:"key"`
	ClientData []byte `json:"clientData"`
	AuthData   []byte `json:"authData"`
	Signature  []byte `json:"signature"`
}

type signedKey struct{}

// answered is what came with a request: what somebody signed, or why that doesn't count.
type answered struct {
	signed *core.Signed
	why    string
}

// SignedBy is what the person behind a request agreed to with their passkey, or nil.
func SignedBy(ctx context.Context) *core.Signed {
	a, _ := ctx.Value(signedKey{}).(answered)
	return a.signed
}

// Unanswered refuses a request with an answer that doesn't count, from somebody whom nobody asks. It was
// put to whoever was signed in here before, and they didn't agree to it in this person's name.
func (s *Service) Unanswered(ctx context.Context) error {
	a, _ := ctx.Value(signedKey{}).(answered)
	p := From(ctx)
	if a.why == "" || p == nil || p.User == nil {
		return nil
	}
	if must, err := s.MustSign(ctx, p.User.ID); err != nil || must {
		return err // and then they're asked themselves
	}
	return domain.Conflict("Your sign-in changed while your passkey was asked for, so nothing was done. Load the page again.")
}

const movedOn = "This changed while you were looking. Read it again."

// readAnswer checks what a passkey signed for this request. A signature that doesn't count is no reason to
// refuse the request: whoever carries it out asks again if it needs one. An error means that nobody knows.
func (s *Service) readAnswer(ctx context.Context, p *Principal, r *http.Request) (context.Context, error) {
	header := r.Header.Get(PasskeyHeader)
	if header == "" || p == nil || p.User == nil || p.SessionID == "" {
		return ctx, nil
	}
	signed, err := s.checkAnswer(ctx, p, header, r.UserAgent())
	if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
		return context.WithValue(ctx, signedKey{}, answered{why: words.Upper(invalid.Message) + "."}), nil
	}
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, signedKey{}, answered{signed: signed}), nil
}

func (s *Service) checkAnswer(ctx context.Context, p *Principal, header, userAgent string) (*core.Signed, error) {
	var a signedRequest
	text, err := base64.RawURLEncoding.DecodeString(header)
	if len(header) > longestAnswer || err != nil || json.Unmarshal(text, &a) != nil {
		return nil, domain.Invalid("passkey", "that answer can't be read; try again")
	}
	// Whatever comes of it, it's used up, over all replicas.
	r, err := s.store.TakePasskeyRequest(ctx, a.ID, p.User.ID, p.SessionID, s.deps.Clock.Now())
	if errors.Is(err, domain.ErrNotFound) {
		return nil, tooLate()
	}
	if err != nil {
		return nil, err
	}
	site := s.site()
	k, err := s.store.PasskeyByCredential(ctx, a.Key)
	if errors.Is(err, domain.ErrNotFound) || err == nil && (k.UserID != p.User.ID || k.Domain != site.Domain) {
		return nil, domain.Invalid("passkey", "this passkey isn't one of yours here; use one from your profile")
	}
	if err != nil {
		return nil, err
	}
	synced, err := site.Used(passkey.Key{ID: k.Credential, Public: k.PublicKey}, challenge(r), a.ClientData, a.AuthData, a.Signature)
	if err != nil {
		return nil, s.refusedPasskey(err)
	}
	s.used(&k, synced, userAgent)
	if err := s.store.UpdatePasskey(ctx, k); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	return &core.Signed{UserID: r.UserID, Action: r.Action(), Input: r.Input, Passkey: k,
		Statement: r.Statement, ClientData: a.ClientData, AuthData: a.AuthData, Signature: a.Signature}, nil
}

// used writes down when and where a passkey was used.
func (s *Service) used(k *domain.Passkey, synced bool, userAgent string) {
	now := s.deps.Clock.Now()
	if k.Synced, k.LastUsedAt = synced, &now; handheld.MatchString(userAgent) {
		k.PhoneUsedAt = &now
	}
}

// AskToSign puts what somebody refused for want of a passkey to the person who's signed in.
func (s *Service) AskToSign(ctx context.Context, needs *core.NeedsPasskey) (PasskeyAsk, error) {
	p := From(ctx)
	if p == nil || p.User == nil || p.SessionID == "" {
		return PasskeyAsk{}, domain.ErrForbidden
	}
	host := s.site().Domain
	keys, err := s.store.Passkeys(ctx, p.User.ID)
	if err != nil {
		return PasskeyAsk{}, err
	}
	q, err := s.ask(ctx, p.User.ID, p.SessionID, needs.Action, needs.Input)
	if err != nil {
		return PasskeyAsk{}, err
	}
	ask := PasskeyAsk{ID: q.ID, Challenge: q.Challenge, Domain: q.Domain, Action: needs.Shown}
	for _, k := range keys {
		if k.Domain == host {
			ask.Keys = append(ask.Keys, k.Credential)
		}
	}
	if a, came := ctx.Value(signedKey{}).(answered); came {
		if ask.Why = a.why; ask.Why == "" {
			ask.Why = movedOn
		}
	}
	return ask, nil
}

// MustSign says whether a person confirms with a passkey before anything acts for them.
func (s *Service) MustSign(ctx context.Context, userID string) (bool, error) {
	return s.store.MustSign(ctx, userID, s.site().Domain)
}

// Signs says whether somebody turned that on, and whether it's in force.
func (s *Service) Signs(ctx context.Context, userID string) (on, inForce bool, err error) {
	if on, err = s.store.SignsApprovals(ctx, userID); err != nil || !on {
		return on, false, err
	}
	inForce, err = s.MustSign(ctx, userID)
	return on, inForce, err
}

// WhoSigns are the people who turned it on.
func (s *Service) WhoSigns(ctx context.Context) ([]string, error) { return s.store.WhoSigns(ctx) }

// AnnounceSigning says at the start if a new address has ended that for somebody, because nobody can sign
// with a passkey for the old one.
func (s *Service) AnnounceSigning(ctx context.Context) error {
	people, err := s.store.WhoSigns(ctx)
	if err != nil || len(people) == 0 {
		return err
	}
	keys, err := s.store.CountPasskeys(ctx, s.site().Domain)
	if err != nil {
		return err
	}
	address := s.site().Domain
	body := "Your passkeys are for Firstline’s old address, and it’s " + address + " now. Add one there, and it asks again."
	if address == "" {
		address = s.deps.Config.PublicURL.Host
		body = "Firstline’s address is " + s.deps.Config.PublicURL.String() + " now, and browsers have no passkeys there. So nobody is asked for one."
	}
	n := 0
	for _, u := range people {
		if keys[u] > 0 {
			// It's in force. If the address changes again, they hear it again.
			if err := s.store.ForgetMoves(ctx, u); err != nil {
				return err
			}
			continue
		}
		n++
		// Once for each address, not at every start.
		if err := s.store.InsertAccountNotice(ctx, domain.AccountNotice{ID: "moved:" + u + ":" + address, UserID: u, CreatedAt: s.deps.Clock.Now(),
			Title: "Approving doesn’t ask for your passkey now", Body: body}); err != nil {
			return err
		}
	}
	if n > 0 {
		s.deps.Log.WarnContext(ctx, "People who turned on that they approve with a passkey have none for this address, so they aren't asked for one until they add it", "people", n, "address", address)
	}
	return nil
}

// CanSign says whether a person has a passkey that works here.
func (s *Service) CanSign(ctx context.Context, userID string) (bool, error) {
	keys, err := s.PasskeysOf(ctx, userID)
	for _, k := range keys {
		if k.Works {
			return true, err
		}
	}
	return false, err
}

type confirmedKey struct{}

// confirmed says that a passkey agreed to this very request, so it needs no recent sign-in either.
func confirmed(ctx context.Context) bool { return ctx.Value(confirmedKey{}) != nil }

// Confirm makes sure that the person behind a request agreed to it with their passkey. action is what they
// read, and request is all of it, because the one can't say everything that's in the other. The context it
// returns is for carrying out that request and nothing else.
func (s *Service) Confirm(ctx context.Context, action string, request []byte) (context.Context, error) {
	p := From(ctx)
	if p == nil || p.User == nil {
		return nil, domain.ErrForbidden
	}
	input, err := s.hashOf(ctx, request)
	if err != nil {
		return nil, err
	}
	signed := SignedBy(ctx)
	if signed == nil || signed.UserID != p.User.ID || signed.Action != action || !hmac.Equal([]byte(signed.Input), []byte(input)) {
		return nil, &core.NeedsPasskey{Action: action, Shown: action, Input: input}
	}
	what, target, _ := strings.Cut(action, "\n")
	if err := s.store.AppendAudit(ctx, p.Actor(), "passkey.confirm", "passkey", signed.Passkey.ID, signed.Passkey.Name,
		map[string]string{"change": what, "request": target}); err != nil {
		return nil, err
	}
	return context.WithValue(ctx, confirmedKey{}, true), nil
}

// hashOf is what stays of a request while somebody is asked about it. It has a key, because there can be a
// password in it, and rows end up in backups.
func (s *Service) hashOf(ctx context.Context, request []byte) (string, error) {
	secret, err := s.deps.Secrets.Ensure(ctx, core.SecretPasskeys, func() (string, error) { return id.Token(""), nil })
	if err != nil {
		return "", err
	}
	key := hmac.New(sha256.New, []byte(secret))
	key.Write([]byte("a request that needs a passkey"))
	sum := hmac.New(sha256.New, key.Sum(nil))
	sum.Write(request)
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// SignApprovals turns on or off that a person's passkey is asked for before anything acts for them. Either
// takes a passkey. Only somebody who has none that works here can turn it off with a recent sign-in.
func (s *Service) SignApprovals(ctx context.Context, userID string, on bool) error {
	if _, err := ownSession(ctx, userID); err != nil {
		return err
	}
	return s.store.AuthTx(ctx, func(ctx context.Context) error {
		can, err := s.CanSign(ctx, userID)
		if err != nil {
			return err
		}
		switch {
		case can && !confirmed(ctx):
			return domain.ErrForbidden // the API asks for it, and would have to be wrong
		case !can && on:
			return domain.Conflict("Add a passkey first.")
		case !can:
			if err := s.fresh(ctx); err != nil {
				return err
			}
		}
		if on {
			// An older version knows nothing of this, and would let an approval through without it.
			if same, err := s.store.SameVersion(ctx); err != nil {
				return err
			} else if !same {
				return domain.Conflict("Firstline is being updated. Try again in a few minutes.")
			}
		}
		u, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		if was, err := s.store.SignsApprovals(ctx, userID); err != nil {
			return err
		} else if was && !on {
			if err := s.tell(ctx, userID, "Approving doesn’t ask for your passkey any more", "That was turned off in your profile. "+ifNotYou); err != nil {
				return err
			}
		}
		return s.signApprovals(ctx, domain.UserActor(userID), u, on)
	})
}

// signApprovals joins a transaction, and says so in the audit log if it changes anything.
func (s *Service) signApprovals(ctx context.Context, by domain.Actor, u domain.User, on bool) error {
	was, err := s.store.SignsApprovals(ctx, u.ID)
	if err != nil || was == on {
		return err
	}
	if err := s.store.SetSignsApprovals(ctx, u.ID, on); err != nil {
		return err
	}
	return s.store.AppendAudit(ctx, by, "passkey.approvals", "user", u.ID, u.Name, map[string]bool{"on": on})
}
