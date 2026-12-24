package chat

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	pause        = 2 * time.Second // after something went wrong, also a panic
	longestPause = time.Minute     // between two tries to connect
	opening      = 30 * time.Second
	// received is how long an app has to take a confirmation. The end of a connection waits for it.
	received = 2 * time.Second
	// again is how long a text is tried again when the database has a problem.
	again = 30 * time.Second
	// overlap is how much of what was heard a look at a gap repeats, because something can have been
	// underway, and clocks differ. Whatever comes twice only counts once.
	overlap = time.Minute
	// places is how many a look at a gap goes through, the threads of the newest incidents first. An app
	// needs a request for each.
	places = 20
)

// line keeps one connection to a bot open.
type line struct {
	*Service
	bot   string
	rooms []room
	// work is what came from an app that keeps nothing for later. It waits here for its turn, so the
	// connection is read all the time.
	work  chan arrival
	noted time.Time
	// barred is what somebody had to change before the app let the bot in.
	barred string
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// listen opens another connection when one ends. If that lasted, it does so at once. Otherwise it
// takes longer each time, because an app can count the tries.
func (l *line) listen(ctx context.Context) {
	l.work = make(chan arrival, 64)
	var worker sync.WaitGroup
	worker.Go(func() {
		for a := range l.work {
			l.take(ctx, a)
		}
	})
	defer worker.Wait()
	defer close(l.work)
	var app channels.Chat
	next := pause
	for ctx.Err() == nil {
		began, err := time.Now(), error(nil)
		l.guard(func() {
			if app == nil {
				// Only this one may take a minute over a request. What has to be said goes through
				// rooms[0].app.
				if app, err = l.Paging.ChatClient(ctx, l.rooms[0].Channel, true); err != nil {
					return
				}
			}
			err = l.converse(ctx, app)
		})
		if time.Since(began) >= longestPause {
			next = 0
		}
		wait(ctx, max(next, channels.RetryAfter(err, l.Clock.Now())))
		next = min(max(pause, 2*next), longestPause)
	}
}

// converse opens one connection and reads it until it ends.
func (l *line) converse(ctx context.Context, app channels.Chat) error {
	queue := app.Features().Queue
	var gap channels.Gap
	if !queue {
		var err error
		if gap, err = l.gap(ctx); err != nil {
			return err
		}
	}
	open, cancel := context.WithTimeout(ctx, opening)
	conn, err := app.Connect(open, gap)
	cancel()
	if err != nil {
		if why, lasts := advice(err); lasts {
			l.barred = why
		}
		l.deaf(ctx, err)
		return err
	}
	defer conn.Close()
	if l.barred != "" { // that can change in the app, and nobody else hears of it
		for _, r := range l.rooms {
			_ = l.DB.EndTrouble(ctx, r.Channel, l.barred)
		}
		l.barred = ""
	}
	if queue {
		return l.poll(ctx, conn)
	}
	if gap.Since.IsZero() { // nothing had to be looked up, and this line may not last a minute
		l.heard(ctx)
	}
	return l.hear(ctx, conn)
}

// deaf notes that the bot can't be listened to right now, and hears that it can.
func (l *line) deaf(ctx context.Context, err error) {
	for _, r := range l.rooms {
		if ctx.Err() == nil {
			l.fails(ctx, r, "read", err)
		}
	}
}

func (l *line) hears(ctx context.Context) {
	for _, r := range l.rooms {
		l.works(ctx, r, "read")
	}
}

// poll reads the queue of an app that keeps what nobody has read yet.
func (l *line) poll(ctx context.Context, conn channels.Connection) error {
	for ctx.Err() == nil {
		next := pause
		l.guard(func() {
			n, err := l.pollOnce(ctx, conn)
			switch {
			case err != nil:
				next = max(pause, channels.RetryAfter(err, l.Clock.Now()))
			case n > 0:
				next = 0
			default:
				next = 50 * time.Millisecond
			}
		})
		wait(ctx, next)
	}
	return ctx.Err()
}

// pollOnce waits for the next updates and carries them out in order. It starts from the place in the
// database, so what couldn't be carried out comes again.
func (l *line) pollOnce(ctx context.Context, conn channels.Connection) (int, error) {
	cursor, _, err := l.DB.Cursor(ctx, l.bot)
	if err != nil {
		return 0, err
	}
	if l.Clock.Now().Sub(cursor.UpdatedAt) >= 24*time.Hour { // the numbers may have started over
		cursor.Seq = 0
	}
	updates, err := conn.Read(ctx, cursor.Seq)
	if err != nil {
		l.deaf(ctx, err)
		return 0, err
	}
	l.hears(ctx)
	for _, u := range updates {
		if err := l.consume(ctx, l.bot, l.rooms, u); err != nil {
			return 0, err
		}
	}
	return len(updates), nil
}

// hear reads a connection to an app that keeps nothing for later.
func (l *line) hear(ctx context.Context, conn channels.Connection) error {
	var open sync.WaitGroup
	defer open.Wait() // or somebody would be told that their press failed, and it didn't
	l.hears(ctx)
	for ctx.Err() == nil {
		list, err := conn.Read(ctx, 0)
		if err != nil {
			l.deaf(ctx, err)
			if errors.Is(err, channels.ErrClosed) {
				return err
			}
			wait(ctx, max(pause, channels.RetryAfter(err, l.Clock.Now())))
			continue
		}
		l.hears(ctx)
		for _, u := range list {
			if u.Event == "" { // nobody could tell whether it came before
				l.Log.Warn("A chat app sent something without an ID", "app", l.rooms[0].name)
				continue
			}
			a := l.arrived(ctx, conn, &open, u)
			select {
			case l.work <- a:
			case <-ctx.Done():
				a.leave()
			}
		}
		l.heard(ctx)
		if len(list) == 0 {
			wait(ctx, 50*time.Millisecond)
		}
	}
	return ctx.Err()
}

// arrival is something that an app may want to have confirmed. Only the first of these two counts,
// and one of them has to be called.
type arrival struct {
	channels.Incoming
	confirm, leave func()
}

// arrived makes sure that the app hears in time that something got here, also if it still waits for
// its turn then.
func (l *line) arrived(ctx context.Context, conn channels.Connection, open *sync.WaitGroup, u channels.Incoming) arrival {
	if u.AnswerBy.IsZero() {
		return arrival{u, func() {}, func() {}}
	}
	open.Add(1)
	var once sync.Once
	confirm := func() {
		once.Do(func() {
			defer open.Done()
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), received)
			defer cancel()
			_ = conn.Received(ctx, u) // without it the app brings it again, or says that it failed
		})
	}
	time.AfterFunc(u.AnswerBy.Sub(l.Clock.Now()), func() { l.guard(confirm) })
	return arrival{u, confirm, func() { once.Do(open.Done) }}
}

// take carries out what arrived, and confirms it once its effects are stored. When they can't be
// stored it isn't confirmed, as long as there's time. The app then tells whoever pressed, or brings
// it again.
func (l *line) take(ctx context.Context, a arrival) {
	first := a.leave
	defer func() { first() }()
	l.guard(func() {
		out, err := l.carryOut(ctx, l.bot, l.rooms, a.Incoming)
		for began := time.Now(); err != nil && a.CallbackID == "" && ctx.Err() == nil && time.Since(began) < again; {
			wait(ctx, pause)
			out, err = l.carryOut(ctx, l.bot, l.rooms, a.Incoming)
		}
		if ctx.Err() != nil && err != nil {
			return // the next one to listen gets it again, if the app has a way to do that
		}
		before := a.confirm
		if err != nil {
			l.Log.Warn("Could not carry out what came from a chat", "app", l.rooms[0].name, "error", err)
			before, out = a.leave, l.sorry(a.Incoming)
		}
		first = func() {}
		l.reply(ctx, l.rooms, a.Incoming, out, before)
	})
}

// sorry says that something got lost here, so whoever it's from can do it again.
func (l *line) sorry(u channels.Incoming) response {
	out := response{answer: "That didn’t work, because Firstline has a problem. Try again in a minute."}
	n := slices.IndexFunc(l.rooms, func(r room) bool { return r.address != "" && r.address == u.Recipient })
	if u.CallbackID == "" && n >= 0 {
		out.room, out.post = l.rooms[n], said(u, out.answer)
	}
	return out
}

// listened is where it's kept when somebody last listened to a bot.
func listened(bot string) string { return "heard:" + bot }

// heard notes once a minute that somebody listens.
func (l *line) heard(ctx context.Context) {
	if now := l.Clock.Now(); now.Sub(l.noted) >= time.Minute && l.DB.SetCursor(ctx, listened(l.bot), 0) == nil {
		l.noted = now
	}
}

// gap is the time since somebody last listened to the bot, which can have been another replica, and
// where people could have written something.
func (l *line) gap(ctx context.Context) (channels.Gap, error) {
	var gap channels.Gap
	last, ok, err := l.DB.Cursor(ctx, listened(l.bot))
	if err != nil || !ok {
		return gap, err
	}
	gap.Since = last.UpdatedAt.Add(-overlap)
	if yesterday := l.Clock.Now().Add(-24 * time.Hour); gap.Since.Before(yesterday) {
		gap.Since = yesterday
	}
	add := func(p channels.Place) {
		if !slices.Contains(gap.Places, p) {
			gap.Places = append(gap.Places, p)
		}
	}
	for _, r := range l.rooms {
		if r.address != "" {
			add(channels.Place{Room: r.address})
		}
	}
	for _, r := range l.rooms {
		if r.address == "" {
			continue
		}
		topics, err := l.DB.ChatTopics(ctx, r.ID, r.rev)
		if err != nil {
			return gap, err
		}
		list, err := l.DB.ChatIncidents(ctx, r.ID, r.rev)
		if err != nil {
			return gap, err
		}
		for _, i := range list {
			if topics[i.ID] != "" && len(gap.Places) < places {
				add(channels.Place{Room: r.address, Thread: topics[i.ID]})
			}
		}
	}
	return gap, nil
}
