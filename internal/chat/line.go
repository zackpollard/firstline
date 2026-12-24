package chat

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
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
	// overlap is how much of what was heard a look at a gap repeats. It can take 80 seconds until a line
	// that's dead is noticed, and until then it counts as heard. Whatever comes twice only counts once.
	overlap = 2 * time.Minute
	// places is how many a look at a gap goes through, the threads of the newest incidents first. An app
	// needs a request for each, and looks is how many run at once.
	places, looks = 20, 5
)

// line keeps one connection to a bot open.
type line struct {
	*Service
	bot   string
	rooms []room
	// apps are the bot with the settings of each room, once they were needed. Only these may take a
	// minute over a request. What has to be said goes through a room's own.
	apps []channels.Chat
	// work is what came from an app that keeps nothing for later. It waits here for its turn, so the
	// connection is read all the time.
	work  chan arrival
	noted time.Time
	// on is the room whose settings the line was opened with, and fresh means that nobody has looked
	// yet whether that ends a problem.
	on    int
	fresh bool
	// behind means that not all of what was missed is looked up yet.
	behind atomic.Bool
	mu     sync.Mutex
	held   []arrival // texts that came in by themselves since then, while holds is true
	holds  bool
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
	l.work, l.apps = make(chan arrival, 64), make([]channels.Chat, len(l.rooms))
	var worker sync.WaitGroup
	worker.Go(func() {
		for a := range l.work {
			l.take(ctx, a)
		}
	})
	defer worker.Wait()
	defer close(l.work)
	next := pause
	for ctx.Err() == nil {
		began, err := time.Now(), error(nil)
		l.guard(func() { err = l.converse(ctx) })
		if time.Since(began) >= longestPause {
			next = 0
		}
		wait(ctx, max(next, channels.RetryAfter(err, l.Clock.Now())))
		next = min(max(pause, 2*next), longestPause)
	}
}

// converse opens one connection and reads it until it ends.
func (l *line) converse(ctx context.Context) error {
	conn, queue, err := l.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	l.fresh = true
	if queue {
		return l.poll(ctx, conn)
	}
	gap, err := l.gap(ctx)
	if err != nil {
		return err
	}
	l.behind.Store(len(gap.places) > 0)
	if !l.behind.Load() { // nothing has to be looked up, and this line may not last a minute
		l.heard(ctx)
		return l.hear(ctx, conn)
	}
	look, stop := context.WithCancel(ctx)
	l.hold()
	var looking sync.WaitGroup
	looking.Go(func() { l.guard(func() { l.catchUp(look, conn, gap) }) })
	defer looking.Wait()
	defer stop()
	return l.hear(ctx, conn)
}

// connect lets the settings of one room open the line. It's the same bot in all of them, but what
// else it needs can be out of date in one and fine in the next, so each has its turn. Those that were
// refused before go first, because nothing else would notice that it's over.
func (l *line) connect(ctx context.Context) (conn channels.Connection, queue bool, err error) {
	var turns, rest []int
	for n, r := range l.rooms {
		if l.barred(ctx, r) != "" {
			turns = append(turns, n)
		} else {
			rest = append(rest, n)
		}
	}
	for _, n := range append(turns, rest...) {
		if l.apps[n] == nil {
			if l.apps[n], err = l.Paging.ChatClient(ctx, l.rooms[n].Channel, true); err != nil {
				return nil, false, err
			}
		}
		open, cancel := context.WithTimeout(ctx, opening)
		conn, err = l.apps[n].Connect(open)
		cancel()
		if err == nil {
			l.on = n
			return conn, l.apps[n].Features().Queue, nil
		}
		why, lasts := advice(err)
		if !lasts {
			l.deaf(ctx, err) // which is the same for all of them
			return nil, false, err
		}
		l.bar(ctx, l.rooms[n], why)
	}
	return nil, false, err
}

// barred is what somebody has to do before the app lets the bot in with the settings of a room. It's
// kept, because the next one to listen has to know when that's over.
func (l *line) barred(ctx context.Context, r room) string {
	c, _, _ := l.DB.Cursor(ctx, "barred:"+r.ID)
	return c.LastError
}

func (l *line) bar(ctx context.Context, r room, why string) {
	if ctx.Err() == nil && r.address != "" && l.DB.FailCursor(ctx, "barred:"+r.ID, why) == nil {
		_ = l.DB.NoteProblem(ctx, r.Channel, why)
	}
}

// letIn ends the problem that kept the bot out, now that its app lets it in with these settings.
// That's often changed in the app itself, and then for every room.
func (l *line) letIn(ctx context.Context) {
	why := l.barred(ctx, l.rooms[l.on])
	if why == "" {
		return
	}
	for _, r := range l.rooms {
		if l.barred(ctx, r) == why && l.DB.EndTrouble(ctx, r.Channel, why) == nil {
			_ = l.DB.AdvanceCursor(ctx, "barred:"+r.ID, 0)
		}
	}
}

// deaf notes that the bot can't be listened to right now, and hears that it can.
func (l *line) deaf(ctx context.Context, err error) {
	why, lasts := advice(err)
	for _, r := range l.rooms {
		switch {
		case ctx.Err() != nil:
		case lasts:
			l.bar(ctx, r, why)
			l.fresh = true
		default:
			l.fails(ctx, r, "read", err)
		}
	}
}

func (l *line) hears(ctx context.Context) {
	if l.fresh {
		l.letIn(ctx)
		l.fresh = false
	}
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
				l.heard(ctx) // until now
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
			l.queue(l.arrived(ctx, conn, &open, u))
		}
		l.heard(ctx)
		if len(list) == 0 {
			wait(ctx, 50*time.Millisecond)
		}
	}
	return ctx.Err()
}

// queue gives something its turn. A text waits until what people wrote before it was looked up.
func (l *line) queue(a arrival) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.holds && a.CallbackID == "" && a.Command == "" {
		l.held = append(l.held, a)
		return
	}
	l.work <- a
}

func (l *line) hold() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.holds = true
}

func (l *line) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range l.held {
		l.work <- a
	}
	l.holds, l.held = false, nil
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

// heard notes once a minute that somebody listens, unless something from before is still missing.
func (l *line) heard(ctx context.Context) {
	if now := l.Clock.Now(); !l.behind.Load() && now.Sub(l.noted) >= time.Minute && l.DB.SetCursor(ctx, listened(l.bot), 0) == nil {
		l.noted = now
	}
}

// gap is the time in which nobody listened, and where people could have written something then.
type gap struct {
	since  time.Time
	places []channels.Place
}

// gap goes back to when somebody last listened to the bot, which can have been another replica.
// Without places there's none.
func (l *line) gap(ctx context.Context) (gap, error) {
	var g gap
	last, ok, err := l.DB.Cursor(ctx, listened(l.bot))
	if err != nil || !ok {
		return g, err
	}
	g.since = last.UpdatedAt.Add(-overlap)
	if yesterday := l.Clock.Now().Add(-24 * time.Hour); g.since.Before(yesterday) {
		g.since = yesterday
	}
	add := func(p channels.Place) {
		if !slices.Contains(g.places, p) {
			g.places = append(g.places, p)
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
			return g, err
		}
		list, err := l.DB.ChatIncidents(ctx, r.ID, r.rev)
		if err != nil {
			return g, err
		}
		for _, i := range list {
			if topics[i.ID] != "" && len(g.places) < places {
				add(channels.Place{Room: r.address, Thread: topics[i.ID]})
			}
		}
	}
	return g, nil
}

// catchUp looks up what people wrote while nobody listened. That goes on beside the line, because a
// press can't wait for it. What can't be looked up now is looked up later, and until then nothing says
// that somebody listened, so that the next line looks there too.
func (l *line) catchUp(ctx context.Context, conn channels.Connection, g gap) {
	defer l.release()
	defer time.AfterFunc(opening, l.release).Stop() // or a slow app would hold up what's new
	turns := make(chan struct{}, looks)
	var once, all sync.WaitGroup
	once.Add(len(g.places))
	for _, place := range g.places {
		all.Go(func() {
			tried := sync.OnceFunc(once.Done)
			defer tried()
			for next := pause; ctx.Err() == nil; next = min(2*next, longestPause) {
				var err error
				l.guard(func() {
					turns <- struct{}{}
					defer func() { <-turns }()
					err = l.missed(ctx, conn, place, g.since)
				})
				if tried(); err == nil {
					return
				}
				wait(ctx, max(next, channels.RetryAfter(err, l.Clock.Now())))
			}
		})
	}
	once.Wait()
	l.release()
	all.Wait()
	if ctx.Err() != nil {
		return
	}
	for _, r := range l.rooms {
		l.works(ctx, r, "look")
	}
	l.behind.Store(false)
}

// missed looks in one place. Its error means that this has to be tried again.
func (l *line) missed(ctx context.Context, conn channels.Connection, p channels.Place, since time.Time) error {
	look, cancel := context.WithTimeout(ctx, opening)
	defer cancel()
	list, err := conn.Missed(look, p, since)
	for _, u := range list {
		if u.Event != "" {
			l.work <- arrival{u, func() {}, func() {}}
		}
	}
	if err == nil || ctx.Err() != nil || errors.Is(err, channels.ErrNoThread) { // nobody can write in one that's gone
		return ctx.Err()
	}
	_, problem := errors.AsType[channels.ChatProblem](err)
	lost := problem || channels.Refused(err)
	l.Log.Warn("Could not look up what people wrote while nobody listened", "app", l.rooms[0].name, "again", !lost, "error", err)
	for _, r := range l.rooms {
		if r.address == p.Room && (problem || !lost) {
			l.fails(ctx, r, "look", err)
		}
	}
	if lost {
		return nil
	}
	return err
}
