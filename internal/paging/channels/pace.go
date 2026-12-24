package channels

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Priority says what goes first when several messages of a bot wait for their turn.
type Priority int

const (
	Refreshing Priority = iota // what a room shows, brought up to date
	Answering                  // the answer to a press, a text or a command
	Paging
)

// Pacer spaces out the messages of each bot, and of each of its chats. Adapters are opened
// again for each delivery, so everything that uses a bot shares one.
type Pacer struct {
	mu      sync.Mutex
	next    map[slot]time.Time
	held    map[slot]time.Time
	paging  map[slot]time.Time // only what was asked for after a page
	waiting map[slot]*[Paging + 1]int
}

type slot [sha256.Size]byte

func chatSlot(account, address string) slot {
	return sha256.Sum256([]byte(account + "\x00" + address))
}

// Wait returns when a message may be sent. It takes the chat's turn first and the bot's
// after that, so a message that waits for a busy chat doesn't hold up the others. When the
// provider asked for a longer wait than ctx has, it says so at once.
func (p *Pacer) Wait(ctx context.Context, account, address string, now time.Time, botInterval, chatInterval time.Duration, priority Priority) error {
	if p == nil {
		return nil
	}
	start := time.Now()
	clock := func() time.Time { return now.Add(time.Since(start)) }
	if err := p.turn(ctx, chatSlot(account, address), clock, chatInterval, priority); err != nil {
		return err
	}
	return p.turn(ctx, sha256.Sum256([]byte(account)), clock, botInterval, priority)
}

func (p *Pacer) turn(ctx context.Context, key slot, clock func() time.Time, interval time.Duration, priority Priority) error {
	defer p.queue(key, priority)()
	for {
		delay, held := p.take(key, clock(), interval, priority)
		if delay <= 0 {
			return nil
		}
		// A refresh can be made later, from what's true then.
		deadline, limited := ctx.Deadline()
		if held && (priority == Refreshing || limited && time.Until(deadline) < delay) {
			return RateLimit(delay)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// queue counts someone who waits, until the function it returns is called.
func (p *Pacer) queue(key slot, priority Priority) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prepare()
	if p.waiting[key] == nil {
		p.waiting[key] = new([Paging + 1]int)
	}
	p.waiting[key][priority]++
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.waiting[key][priority]--
	}
}

func (p *Pacer) prepare() {
	if p.next == nil {
		p.next, p.held, p.paging, p.waiting = map[slot]time.Time{}, map[slot]time.Time{}, map[slot]time.Time{}, map[slot]*[Paging + 1]int{}
	}
}

// take reserves the turn if it's free now. Otherwise it returns when to ask again, and
// whether that's because the provider asked for it.
func (p *Pacer) take(key slot, now time.Time, interval time.Duration, priority Priority) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if left := p.holds(priority)[key].Sub(now); left > 0 {
		return left, true
	}
	delay := p.next[key].Sub(now)
	for _, ahead := range p.waiting[key][priority+1:] {
		if ahead > 0 {
			delay = max(delay, 50*time.Millisecond)
		}
	}
	if delay <= 0 {
		p.next[key] = now.Add(interval)
	}
	return delay, false
}

// holds is what stops a message. A page has only its own, because it matters more than whatever
// else the provider had enough of.
func (p *Pacer) holds(priority Priority) map[slot]time.Time {
	if priority == Paging {
		return p.paging
	}
	return p.held
}

// Hold stops messages to a chat for as long as its provider asked. After a page that's all of
// them, and after anything else all but the pages.
func (p *Pacer) Hold(account, address string, until time.Time, priority Priority) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prepare()
	key := chatSlot(account, address)
	for of := range priority + 1 {
		if holds := p.holds(of); until.After(holds[key]) {
			holds[key] = until
		}
	}
}

// Held is how long a message to a chat still has to wait.
func (p *Pacer) Held(account, address string, now time.Time, priority Priority) time.Duration {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return max(0, p.holds(priority)[chatSlot(account, address)].Sub(now))
}

// Do sends one request about a chat. What the app wants left alone isn't asked for again before
// that's over, because each try can make the wait longer. Only a page's own limit holds up a page.
func (p *Pacer) Do(account, address string, now func() time.Time, priority Priority, send func() error) error {
	if p == nil {
		return send()
	}
	if left := p.Held(account, address, now(), priority); left > 0 {
		return RateLimit(left)
	}
	err := send()
	if errors.Is(err, StatusError(http.StatusTooManyRequests)) {
		at := now()
		p.Hold(account, address, at.Add(max(5*time.Second, RetryAfter(err, at))), priority)
	}
	return err
}

// RateLimit is the error for a message that has to wait that long.
func RateLimit(wait time.Duration) error {
	return rateLimit{http.StatusTooManyRequests, strconv.Itoa(int((wait + time.Second - 1) / time.Second))}
}
