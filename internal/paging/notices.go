package paging

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	// nightTestIn is long enough for a phone that lies still to go into its deepest sleep.
	nightTestIn    = 2 * time.Hour
	nightTestRetry = 15 * time.Second
	nightTestTries = 5 * time.Minute

	accountRetry = time.Minute
	accountTries = 24 * time.Hour
)

// signInLeads are how long before a sign-in ends its owner hears about it. The second time is for
// whoever put it off.
var signInLeads = []time.Duration{7 * 24 * time.Hour, 2 * 24 * time.Hour}

// Notices tells people what they should know about their own phone. It's a loop of its own, so that
// nothing in it can hold up a page.
type Notices struct{ s *Service }

func (s *Service) Notices() *Notices { return &Notices{s: s} }

func (*Notices) Name() string    { return "notices" }
func (*Notices) Wakes() []string { return []string{core.EventSettingsChanged} }

func (n *Notices) Tick(ctx context.Context) (time.Time, error) {
	next, err := n.nightTests(ctx)
	again, problem := n.accounts(ctx)
	return earlier(next, again), errors.Join(err, problem, n.signIns(ctx))
}

func (n *Notices) nightTests(ctx context.Context) (time.Time, error) {
	planned, err := n.s.d.Store.NightTests(ctx)
	if err != nil {
		return time.Time{}, err
	}
	now := n.s.d.Clock.Now()
	var next time.Time
	var jobs []func() error
	for _, ch := range planned {
		if ch.NightTestAt.After(now) {
			next = *ch.NightTestAt
			break
		}
		jobs = append(jobs, func() error { return n.nightTest(ctx, ch, now) })
	}
	if len(jobs) == 0 {
		return next, nil
	}
	return earlier(next, now.Add(nightTestRetry)), parallel(jobs)
}

func (n *Notices) nightTest(ctx context.Context, ch domain.Channel, now time.Time) error {
	owner, err := n.s.d.Store.User(ctx, ch.UserID)
	if err != nil {
		return err
	}
	if ch.Enabled && !owner.Disabled {
		m := test
		m.Title = "Firstline night test"
		m.Body = "Sent at " + local(owner, now).Format("15:04") + ", as loud as an urgent page. If you only saw it later, your channels in Firstline say what to change on this phone."
		failed, err := n.s.Channels().send(ctx, ch, m, &now)
		if err != nil || failed != nil && !channels.Refused(failed) && now.Before(ch.NightTestAt.Add(nightTestTries)) {
			return err // It's tried again, like a page.
		}
	}
	if err := n.s.d.Store.EndNightTest(ctx, ch); err != nil {
		return err
	}
	return n.s.d.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", nil)
}

// signIns tells people that the sign-in on their phone is about to end. Otherwise they'd find out
// at night, with a page to look into.
func (n *Notices) signIns(ctx context.Context) error {
	now := n.s.d.Clock.Now()
	ending, err := n.s.d.Store.SessionsEnding(ctx, now, now.Add(slices.Max(signInLeads)))
	var problems []error
	for _, v := range ending {
		if device := handhelds[handheld.FindString(v.UserAgent)]; device != "" && tellNow(v, now) {
			problems = append(problems, n.signIn(ctx, v, device, now))
		}
	}
	return errors.Join(append(problems, err)...)
}

// tellNow reports whether nobody has heard yet of a sign-in that ends this soon. Using it puts its end
// off, so they hear again if it's forgotten once more.
func tellNow(v domain.Session, now time.Time) bool {
	return slices.ContainsFunc(signInLeads, func(lead time.Duration) bool {
		from := v.ExpiresAt.Add(-lead)
		return !now.Before(from) && (v.WarnedAt == nil || v.WarnedAt.Before(from))
	})
}

func (n *Notices) signIn(ctx context.Context, v domain.Session, device string, now time.Time) error {
	user, err := n.s.d.Store.User(ctx, v.UserID)
	if err != nil || !daytime(user, now) {
		return err
	}
	// Whoever signed in again leaves the old sign-in behind.
	active, err := n.s.d.Store.ActiveSessions(ctx, v.UserID, now)
	if err != nil || slices.ContainsFunc(active, func(o domain.Session) bool {
		return o.ExpiresAt.After(v.ExpiresAt) && sameBrowser(o.UserAgent, v.UserAgent)
	}) {
		return err
	}
	list, err := n.quiet(ctx, v.UserID)
	if err != nil {
		return err
	}
	if len(list) == 0 || !n.s.warned.Allow(now, v.ID, 1) {
		return nil
	}
	if told, err := n.s.d.Store.WarnSession(ctx, v, now); err != nil || !told {
		return err
	}
	went, later, err := n.tell(ctx, list, signInMessage(v, device, local(user, v.ExpiresAt).Format("Monday 2 January"), n.s.d.PublicURL.String()))
	if !went && later {
		return errors.Join(err, n.s.d.Store.UnwarnSession(context.WithoutCancel(ctx), v, now)) // tried again within the hour
	}
	return err
}

// quiet are the channels for what only its owner should hear, and what isn't worth a page.
func (n *Notices) quiet(ctx context.Context, userID string) ([]domain.Channel, error) {
	list, err := n.s.d.Store.Channels(ctx, userID)
	return slices.DeleteFunc(list, func(ch domain.Channel) bool {
		// A phone call is for a page, and a group doesn't need to know.
		e, _ := channels.Providers.Lookup(string(ch.Kind))
		return !ch.Enabled || ch.UrgentOnly || e.Has("title") || n.s.group(ctx, ch)
	}), err
}

// tell sends a message to all of them. It reports whether it went out anywhere, and whether it could
// where it didn't. What comes next has to know that, so this ends even if Firstline does.
func (n *Notices) tell(ctx context.Context, list []domain.Channel, m channels.Message) (went, later bool, err error) {
	ctx = context.WithoutCancel(ctx)
	var sent, again atomic.Bool
	var jobs []func() error
	for _, ch := range list {
		jobs = append(jobs, func() error {
			failed, err := n.s.Channels().send(ctx, ch, m, nil)
			if failed == nil {
				sent.Store(true)
			} else if !channels.Refused(failed) {
				again.Store(true)
			}
			return err
		})
	}
	err = parallel(jobs)
	return sent.Load(), again.Load(), err
}

// accounts tells people what changed about how they sign in and approve. They know, unless it was
// somebody else.
func (n *Notices) accounts(ctx context.Context) (next time.Time, err error) {
	waiting, err := n.s.d.Store.AccountNotices(ctx)
	if err != nil {
		return next, err
	}
	now := n.s.d.Clock.Now()
	var problems []error
	for _, v := range waiting {
		list, err := n.quiet(ctx, v.UserID)
		if err != nil {
			return next, errors.Join(append(problems, err)...)
		}
		went, later, err := n.tell(ctx, list, channels.Message{Title: v.Title, Body: v.Body,
			URL: n.s.d.PublicURL.JoinPath("app", "me").String() + "#passkeys", CanWait: true, Final: true})
		if !went && later && now.Before(v.CreatedAt.Add(accountTries)) {
			next = now.Add(accountRetry)
			problems = append(problems, err)
			continue
		}
		// Only now: hearing it twice after a crash is better than never.
		problems = append(problems, err, n.s.d.Store.EndAccountNotice(context.WithoutCancel(ctx), v.ID, now))
	}
	return next, errors.Join(problems...)
}

func signInMessage(v domain.Session, device, day, address string) channels.Message {
	m := channels.Message{Title: "Sign in to Firstline again soon", CanWait: true, Final: true}
	if v.ExpiresAt.Before(v.CreatedAt.Add(domain.SessionMax)) {
		m.Title = "Open Firstline on your phone soon"
		m.Body = "You haven't opened it on " + device + " for a while, so you'll be signed out there on " + day + ". Open it once before then, and a page at night doesn't start with signing in."
	} else {
		m.Body = "Your sign-in on " + device + " ends on " + day + ". Sign in again before then, and a page at night doesn't start with it."
	}
	m.Body += "\n" + address
	return m
}

// handheld finds what people carry with them, and handhelds are the words for it.
var (
	handheld  = regexp.MustCompile(`iPhone|iPad|Android`)
	handhelds = map[string]string{"iPhone": "an iPhone", "iPad": "an iPad", "Android": "an Android device"}
	numbers   = regexp.MustCompile(`[0-9._]+`)
)

// sameBrowser compares what two browsers say about themselves besides their versions.
func sameBrowser(a, b string) bool {
	return numbers.ReplaceAllString(a, "") == numbers.ReplaceAllString(b, "")
}

// group reports whether a channel is a chat with others in it. A chat app's webhook address doesn't say
// where it leads, and it's hardly ever a private chat.
func (s *Service) group(ctx context.Context, ch domain.Channel) bool {
	app, err := s.Chat(ctx, ch)
	if err != nil {
		e, _ := channels.Providers.Lookup(string(ch.Kind))
		return errors.Is(err, domain.ErrForbidden) && e.Has("chat")
	}
	_, account := app.Address()
	return account == ""
}

// PlanNightTest sends a test in two hours, when the phone sleeps.
func (c *Channels) PlanNightTest(ctx context.Context, channelID string) (*domain.Channel, error) {
	ch, err := c.s.d.Store.Channel(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if !ch.Enabled {
		return nil, domain.Invalid("channel", "is switched off, so the test wouldn't be sent")
	}
	at := c.s.d.Clock.Now().Add(nightTestIn).Truncate(time.Millisecond)
	if err := c.s.d.Store.PlanNightTest(ctx, ch.ID, &at); err != nil {
		return nil, err
	}
	ch.NightTestAt = &at
	ch = c.clean(ctx, ch)
	return &ch, nil
}

func (c *Channels) CancelNightTest(ctx context.Context, channelID string) error {
	return c.s.d.Store.PlanNightTest(ctx, channelID, nil)
}
