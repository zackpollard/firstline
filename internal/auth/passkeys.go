package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/passkey"
)

const (
	maxPasskeys = 20
	// askFor is how long an answer may take, which is what the standard suggests (section 15.1).
	askFor = 5 * time.Minute
)

// site is where passkeys work. It comes from the settings, never from a request, which can claim any
// address. It's the zero Site when browsers have none there.
func (s *Service) site() passkey.Site { return passkey.At(s.deps.Config.PublicURL) }

// PasskeyQuestion is what a page has a browser ask a passkey.
type PasskeyQuestion struct {
	ID        string   `json:"id,omitempty" doc:"Goes back with the answer"`
	Challenge []byte   `json:"challenge"`
	Domain    string   `json:"domain" doc:"The relying party ID"`
	UserID    string   `json:"userId,omitempty" doc:"Whose new passkey it's about"`
	Exclude   [][]byte `json:"exclude,omitempty" doc:"The passkeys that this person has. A device doesn't make a second one"`
}

// NewPasskey is what a browser answers when it has made a passkey.
type NewPasskey struct {
	ClientData []byte `json:"clientData" maxLength:"8192"`
	AuthData   []byte `json:"authData" maxLength:"8192"`
	PublicKey  []byte `json:"publicKey" maxLength:"2048" doc:"As a SubjectPublicKeyInfo"`
}

// Passkeys says where passkeys work, which is nowhere when it's empty, and whether anybody has one there.
func (s *Service) Passkeys(ctx context.Context) (address string, any bool, err error) {
	site := s.site()
	if site.Origin == "" {
		return "", false, nil
	}
	any, err = s.store.AnyPasskey(ctx, site.Domain)
	return site.Origin, any, err
}

// CountPasskeys says how many passkeys can sign in each person who has any.
func (s *Service) CountPasskeys(ctx context.Context) (map[string]int, error) {
	return s.store.CountPasskeys(ctx, s.site().Domain)
}

func (s *Service) PasskeysOf(ctx context.Context, userID string) ([]domain.Passkey, error) {
	if !isPerson(ctx, userID) {
		return nil, domain.ErrForbidden
	}
	keys, err := s.store.Passkeys(ctx, userID)
	for i := range keys {
		keys[i].Works = keys[i].Domain == s.site().Domain
	}
	return keys, err
}

// ownSession is the browser in which this person is signed in. The command line and tokens have none.
func ownSession(ctx context.Context, userID string) (string, error) {
	p := From(ctx)
	if p == nil || p.SessionID == "" || !isPerson(ctx, userID) {
		return "", domain.ErrForbidden
	}
	return p.SessionID, nil
}

func noPasskeysHere() error {
	return domain.Conflict("Passkeys need an https address with a name, such as https://firstline.example.com. FIRSTLINE_PUBLIC_URL has none.")
}

func tooManyPasskeys() error {
	return domain.Conflict("You have %d passkeys, and there can't be more. Remove one that you don't use.", maxPasskeys)
}

// AskForNewPasskey begins to add a passkey. It takes a recent sign-in, because a passkey lets somebody
// sign in for good. Adding one then only takes what this leaves behind.
func (s *Service) AskForNewPasskey(ctx context.Context, userID string) (PasskeyQuestion, error) {
	session, err := ownSession(ctx, userID)
	if err != nil {
		return PasskeyQuestion{}, err
	}
	if err := s.fresh(ctx); err != nil {
		return PasskeyQuestion{}, err
	}
	site := s.site()
	if site.Origin == "" {
		return PasskeyQuestion{}, noPasskeysHere()
	}
	keys, err := s.store.Passkeys(ctx, userID)
	if err != nil {
		return PasskeyQuestion{}, err
	}
	if len(keys) >= maxPasskeys {
		return PasskeyQuestion{}, tooManyPasskeys()
	}
	by := ""
	if confirmed(ctx) {
		by = agreedTo
	}
	q, err := s.ask(ctx, userID, session, addPasskey, by)
	q.UserID = userID
	for _, k := range keys {
		if k.Domain == site.Domain {
			q.Exclude = append(q.Exclude, k.Credential)
		}
	}
	return q, err
}

// addPasskey is what's asked for a new passkey. No answer to anything else can add one.
const addPasskey = "add a passkey"

// agreedTo marks that question when a passkey that they have agreed to another one.
const agreedTo = "agreed"

// ask writes down what somebody is asked to sign. A passkey signs the hash of the statement.
func (s *Service) ask(ctx context.Context, userID, sessionID, action, input string) (PasskeyQuestion, error) {
	site, now := s.site(), s.deps.Clock.Now()
	r := domain.PasskeyRequest{ID: id.New("pkr"), UserID: userID, SessionID: sessionID, ExpiresAt: now.Add(askFor), Input: input,
		Statement: domain.PasskeyStatement(site.Origin, userID, now, rand.Text(), action)}
	if err := s.store.InsertPasskeyRequest(ctx, r); err != nil {
		return PasskeyQuestion{}, err
	}
	return PasskeyQuestion{ID: r.ID, Challenge: challenge(r), Domain: site.Domain}, nil
}

func challenge(r domain.PasskeyRequest) []byte {
	sum := sha256.Sum256([]byte(r.Statement))
	return sum[:]
}

// AddPasskey takes the answer to AskForNewPasskey, once.
func (s *Service) AddPasskey(ctx context.Context, userID, requestID, name string, answer NewPasskey) (*domain.Passkey, error) {
	session, err := ownSession(ctx, userID)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if err := checkName(name); err != nil {
		return nil, err
	}
	// Outside the transaction below, so it's used up whatever comes of it.
	r, err := s.store.TakePasskeyRequest(ctx, requestID, userID, session, s.deps.Clock.Now())
	if errors.Is(err, domain.ErrNotFound) {
		return nil, tooLate()
	}
	if err == nil && r.Action() != addPasskey {
		// It was put to a passkey that they have. Whoever only has their session could have asked for it.
		err = tooLate()
	}
	if err != nil {
		return nil, err
	}
	site := s.site()
	made, err := site.Created(challenge(r), answer.ClientData, answer.AuthData, answer.PublicKey)
	if err != nil {
		return nil, s.refusedPasskey(err)
	}
	now := s.deps.Clock.Now()
	k := domain.Passkey{ID: id.New("pky"), UserID: userID, Credential: made.ID, PublicKey: made.Public, Domain: site.Domain, Works: true,
		Name: name, Synced: made.Synced, CreatedAt: now}
	err = s.store.AuthTx(ctx, func(ctx context.Context) error {
		u, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		if u.Disabled {
			return domain.ErrForbidden
		}
		if err := s.store.CheckSession(ctx, userID, session, now); err != nil {
			return err
		}
		// They may have turned it on since they were asked.
		if must, err := s.MustSign(ctx, userID); err != nil {
			return err
		} else if must && r.Input != agreedTo {
			return domain.Conflict("You turned on “Ask for my passkey before I approve” meanwhile, so start again: this takes one that you have.")
		}
		keys, err := s.store.Passkeys(ctx, userID)
		if err != nil {
			return err
		}
		if len(keys) >= maxPasskeys {
			return tooManyPasskeys()
		}
		if err := s.store.InsertPasskey(ctx, k); err != nil {
			return err
		}
		if err := s.tell(ctx, userID, "A passkey was added to your account", "“"+k.Name+"” can sign in as you now. "+ifNotYou); err != nil {
			return err
		}
		return s.store.AppendAudit(ctx, domain.UserActor(userID), "passkey.add", "passkey", k.ID, k.Name, nil)
	})
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *Service) RenamePasskey(ctx context.Context, userID, passkeyID, name string) (*domain.Passkey, error) {
	if !isPerson(ctx, userID) {
		return nil, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if err := checkName(name); err != nil {
		return nil, err
	}
	var out *domain.Passkey
	err := s.store.AuthTx(ctx, func(ctx context.Context) error {
		keys, err := s.PasskeysOf(ctx, userID)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if k.ID != passkeyID {
				continue
			}
			k.Name, out = name, &k
			if err := s.store.UpdatePasskey(ctx, k); err != nil {
				return err
			}
			return s.store.AppendAudit(ctx, domain.UserActor(userID), "passkey.rename", "passkey", k.ID, k.Name, nil)
		}
		return domain.ErrNotFound
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RemovePasskey also signs the person out everywhere else, like a new password does: whoever has a lost
// phone has what's signed in on it too.
func (s *Service) RemovePasskey(ctx context.Context, userID, passkeyID string) error {
	session, err := ownSession(ctx, userID)
	if err != nil {
		return err
	}
	if passkeyID == "" {
		return domain.ErrNotFound
	}
	if err := s.fresh(ctx); err != nil {
		return err
	}
	return s.store.AuthTx(ctx, func(ctx context.Context) error {
		inForce, err := s.MustSign(ctx, userID)
		if err != nil {
			return err
		}
		keys, err := s.store.Passkeys(ctx, userID)
		if err != nil {
			return err
		}
		var name string
		for _, k := range keys {
			if k.ID == passkeyID {
				name = k.Name
			}
		}
		gone, err := s.deletePasskeys(ctx, domain.UserActor(userID), domain.User{ID: userID}, passkeyID)
		if err != nil {
			return err
		}
		if gone == 0 {
			return domain.ErrNotFound
		}
		// It would go out of force without anybody having turned it off.
		if can, err := s.CanSign(ctx, userID); err != nil {
			return err
		} else if inForce && !can {
			return domain.Conflict("Turn off “Ask for my passkey before I approve” first. This is your last passkey here.")
		}
		if err := s.tell(ctx, userID, "A passkey was removed from your account", "“"+name+"” can’t sign in as you any more, and other browsers were signed out. "+ifNotYou); err != nil {
			return err
		}
		return s.store.DeleteOtherSessions(ctx, userID, session)
	})
}

// RemovePasskeys removes all passkeys of somebody else, who may have lost them, and signs that person out
// everywhere. Nobody is asked for one any more then. It says how many there were. Without any, nothing changes.
func (s *Service) RemovePasskeys(ctx context.Context, by domain.Actor, userID string) (gone int, err error) {
	// They're in their own profile, one by one.
	if by.Kind == domain.ActorUser && by.ID == userID {
		return 0, domain.Conflict("Remove your own passkeys in your profile.")
	}
	err = s.adminTx(ctx, by, func(ctx context.Context) error {
		if err := s.fresh(ctx); err != nil {
			return err
		}
		u, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		if gone, err = s.deletePasskeys(ctx, by, u, ""); err != nil || gone == 0 {
			return err
		}
		return s.store.DeleteOtherSessions(ctx, userID, "")
	})
	return gone, err
}

// deletePasskeys joins the transaction that also ends the sessions. Without an ID it's all of them, and
// then there's nothing left to ask for before an approval.
func (s *Service) deletePasskeys(ctx context.Context, by domain.Actor, u domain.User, passkeyID string) (int, error) {
	gone, err := s.store.DeletePasskeys(ctx, u.ID, passkeyID)
	if err != nil {
		return 0, err
	}
	if passkeyID == "" && len(gone) > 0 {
		if err := s.signApprovals(ctx, by, u, false); err != nil {
			return 0, err
		}
		if err := s.tell(ctx, u.ID, "Your passkeys were removed", "An admin did that. You’re signed out everywhere, and approving doesn’t ask for a passkey any more. Sign in another way, then add a new one. If you didn’t ask for this, talk to them."); err != nil {
			return 0, err
		}
	}
	var of any
	if by != domain.UserActor(u.ID) {
		of = map[string]string{"account": u.Name}
	}
	for _, k := range gone {
		if err := s.store.AppendAudit(ctx, by, "passkey.remove", "passkey", k.ID, k.Name, of); err != nil {
			return 0, err
		}
	}
	return len(gone), nil
}

const ifNotYou = "If that wasn’t you, look at your profile now: remove what you don’t know, and change your password."

// tell leaves a message for somebody about their account, in the transaction that changes it.
func (s *Service) tell(ctx context.Context, userID, title, body string) error {
	return s.store.InsertAccountNotice(ctx, domain.AccountNotice{ID: id.New("ntc"), UserID: userID, Title: title, Body: body, CreatedAt: s.deps.Clock.Now()})
}

func tooLate() error {
	return domain.Invalid("passkey", "that took longer than five minutes, or it was used before; try again")
}

// refusedPasskey says what somebody can do about an answer that isn't taken.
func (s *Service) refusedPasskey(err error) error {
	switch {
	case errors.Is(err, passkey.ErrStale):
		return tooLate()
	case errors.Is(err, passkey.ErrAddress):
		return domain.Invalid("passkey", "passkeys only work at %s", s.site().Origin)
	case errors.Is(err, passkey.ErrNobody), errors.Is(err, passkey.ErrKind), errors.Is(err, passkey.ErrBackup), errors.Is(err, passkey.ErrSignature):
		return domain.Invalid("passkey", "%s", err)
	}
	return err
}
