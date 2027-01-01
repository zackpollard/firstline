package watchdog

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	pagingProblem = "Firstline cannot deliver pages"
	unavailable   = "Firstline is not responding"
)

// state is everything a restart mustn't forget.
type state struct {
	// Since is when each current problem began.
	Since map[string]time.Time `json:"since"`
	// Bad is when the last good poll was followed by a bad one.
	Bad time.Time `json:"bad,omitzero"`
	// Loops are the loop problems the leader last reported, at LoopsAt.
	Loops   []string  `json:"loops,omitempty"`
	LoopsAt time.Time `json:"loopsAt,omitzero"`
	// Outage is set from the first page until everyone paged knows it's over.
	Outage string `json:"outage,omitempty"`
	Over   bool   `json:"over,omitempty"`
	Acked  bool   `json:"acked,omitempty"`
	// Known are the current problems that someone has acknowledged.
	Known    []string             `json:"known,omitempty"`
	Channels map[string]*delivery `json:"channels,omitempty"`
	// Offered is set once a page offered the actions. Asked, Ran and Outcome are about those.
	Offered bool     `json:"offered,omitempty"`
	Asked   *asked   `json:"asked,omitempty"`
	Ran     []ran    `json:"ran,omitempty"`
	Outcome *outcome `json:"outcome,omitempty"`
	// Obsolete are repeating pages still to be cancelled, whichever outage they were for.
	Obsolete []receipt `json:"obsolete,omitempty"`
}

// receipt is a page that its provider repeats by itself until Expires.
type receipt struct {
	Channel string    `json:"channel"`
	ID      string    `json:"id"`
	Expires time.Time `json:"expires"`
}

// clear forgets the outage, but not what a provider is still repeating or somebody has yet to hear.
func (st *state) clear() {
	st.retire()
	*st = state{Loops: st.Loops, LoopsAt: st.LoopsAt, Obsolete: st.Obsolete, Outcome: st.Outcome}
}

// retire marks every page a provider is repeating for cancellation.
func (st *state) retire() {
	for _, key := range slices.Sorted(maps.Keys(st.Channels)) {
		if d := st.Channels[key]; d != nil && d.Receipt != "" {
			st.Obsolete = append(st.Obsolete, receipt{key, d.Receipt, d.Expires})
			d.Receipt = ""
		}
	}
}

// delivery is what one channel has been sent in this outage.
type delivery struct {
	Next     time.Time `json:"next"`
	Failures int       `json:"failures,omitempty"`
	// Told are the problems its last page named.
	Told []string `json:"told,omitempty"`
	// Receipt is a page that the provider repeats by itself until Expires.
	Receipt string    `json:"receipt,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
	// Offset is how far the bot's updates have been read.
	Offset int64 `json:"offset,omitempty"`
	Done   bool  `json:"done,omitempty"`
}

// waiting reports whether until is still ahead. It's never further away than most,
// unless the clock was set back since.
func waiting(now, until time.Time, most time.Duration) bool {
	return now.Before(until) && until.Sub(now) <= most
}

func readState(path string) (state, error) {
	var st state
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil || st.Outage != "" && st.Channels == nil {
		return state{}, errors.New("the file is damaged")
	}
	return st, nil
}

// save keeps the state for a restart. Paging goes on without it: after a restart
// someone may be paged again, which is better than nobody being paged at all.
func (w *watch) save() {
	if err := w.write(); err != nil {
		w.log.Error("Could not save the watchdog state, so a restart during an outage will page again", "error", err)
	}
}

func (w *watch) write() error {
	dir := filepath.Dir(w.cfg.State)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".watchdog-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(w.state)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), w.cfg.State)
}

// reconcile takes the problems of the latest poll, each with when it began, and
// pages, repeats or announces the end.
func (w *watch) reconcile(ctx context.Context, issues map[string]time.Time) {
	st := &w.state
	if st.Outcome != nil && len(issues) == 0 {
		st.Outcome.Again = "" // nobody reads its button any more
	}
	w.tell(ctx)
	switch {
	case len(issues) > 0:
		w.outage(ctx, issues)
	case st.Outage != "":
		w.announceEnd(ctx)
	case !st.Bad.IsZero():
		st.clear()
		w.save()
	}
	w.cancelObsolete(ctx)
}

func (w *watch) outage(ctx context.Context, issues map[string]time.Time) {
	st := &w.state
	due := w.due(issues)
	if len(due) == 0 {
		w.save()
		return
	}
	// A new outage needs an acknowledgement of its own, even if not everyone
	// heard that the last one was over.
	if st.Over {
		since, bad, before := st.Since, st.Bad, st.Ran
		st.clear()
		st.Since, st.Bad, st.Ran = since, bad, before
	}
	w.presses(ctx, false)
	st.Offered = st.Offered || len(w.cfg.Actions) > 0 && slices.Contains(due, unavailable)
	isNew := func(problem string) bool { return !slices.Contains(st.Known, problem) }
	if st.Outage == "" || st.Acked && slices.ContainsFunc(w.lasting(), isNew) {
		st.Outage, st.Acked, st.Channels = id.New("out"), false, map[string]*delivery{}
	}
	w.save()
	for _, ch := range w.cfg.Channels {
		if !st.Acked && ctx.Err() == nil {
			w.page(ctx, ch, due)
		}
	}
}

// due records the problems and returns those that have lasted long enough to page for.
func (w *watch) due(issues map[string]time.Time) []string {
	st, now := &w.state, w.clk.Now()
	for problem, since := range issues {
		if prior, ok := st.Since[problem]; ok && prior.Before(since) {
			issues[problem] = prior
		}
	}
	st.Since = issues
	// One that went away and comes back is news again.
	st.Known = slices.DeleteFunc(st.Known, func(problem string) bool { _, still := issues[problem]; return !still })
	if st.Bad.IsZero() || st.Bad.After(now) {
		st.Bad = now
	}
	if due := w.lasting(); len(due) > 0 {
		return due
	}
	// Problems that take turns never last, but nothing has been right in between.
	if now.Sub(st.Bad) >= max(w.cfg.After, w.cfg.PagingAfter) {
		return slices.Sorted(maps.Keys(issues))
	}
	return nil
}

// lasting returns the current problems that have each gone on for long enough.
func (w *watch) lasting() []string {
	var out []string
	for _, problem := range slices.Sorted(maps.Keys(w.state.Since)) {
		after := w.cfg.After
		if problem == pagingProblem {
			after = w.cfg.PagingAfter
		}
		if w.clk.Now().Sub(w.state.Since[problem]) >= after {
			out = append(out, problem)
		}
	}
	return out
}

func (w *watch) page(ctx context.Context, ch channel, due []string) {
	now := w.clk.Now()
	d := w.state.Channels[ch.key()]
	if d == nil {
		d = &delivery{}
		w.state.Channels[ch.key()] = d
	}
	if waiting(now, d.Next, w.cfg.Repeat) || d.Receipt != "" && waiting(now, d.Expires, channels.WatchExpiry) {
		return
	}
	d.Receipt, d.Told = "", due
	sent, err := w.deliver(ctx, ch, d, strings.Join(due, ". ")+".", false)
	if err == nil && sent != "" {
		d.Receipt, d.Expires = sent, now.Add(channels.WatchExpiry)
	}
	w.save()
}

// announceEnd tells everyone who was paged that it's over, then forgets the outage.
func (w *watch) announceEnd(ctx context.Context) {
	st := &w.state
	st.Since, st.Bad = nil, time.Time{} // the next problem counts from its own beginning
	if !st.Over {
		st.Over = true
		st.retire()
		for _, d := range st.Channels {
			d.Next, d.Failures = time.Time{}, 0
		}
	}
	left := false
	for _, ch := range w.cfg.Channels {
		d := st.Channels[ch.key()]
		if d == nil || d.Done {
			continue
		}
		if !waiting(w.clk.Now(), d.Next, w.cfg.Repeat) {
			_, err := w.deliver(ctx, ch, d, "Firstline is back to normal."+w.left(), true)
			// The outage is over, so this isn't worth trying for ever.
			d.Done = err == nil || d.Failures >= 8
		}
		left = left || !d.Done
	}
	if !left {
		st.clear()
	}
	w.save()
}

// cancelObsolete stops providers from repeating pages that no longer matter.
func (w *watch) cancelObsolete(ctx context.Context) {
	st := &w.state
	before := len(st.Obsolete)
	st.Obsolete = slices.DeleteFunc(st.Obsolete, func(r receipt) bool {
		at := slices.IndexFunc(w.cfg.Channels, func(ch channel) bool { return ch.key() == r.Channel })
		return at < 0 || !waiting(w.clk.Now(), r.Expires, channels.WatchExpiry) || w.cancel(ctx, w.cfg.Channels[at], r.ID)
	})
	if len(st.Obsolete) != before {
		w.save()
	}
}

// deliver sends a message. Its next time is saved before the provider is asked, so a
// crash with an unknown outcome doesn't page twice in a row.
func (w *watch) deliver(ctx context.Context, ch channel, d *delivery, message string, recovered bool) (string, error) {
	now := w.clk.Now()
	d.Next = now.Add(w.cfg.Repeat)
	w.save()
	receipt, err := w.send(ctx, ch, d, message, recovered)
	if err != nil {
		// It may have arrived all the same, so don't send it at every poll.
		d.Next = now.Add(min(w.cfg.Interval<<min(d.Failures, 10), w.cfg.Repeat))
		d.Failures++
		w.log.Warn("Watchdog delivery failed", "kind", ch.Kind, "error", err)
		return "", err
	}
	d.Failures = 0
	return receipt, nil
}

func (ch channel) key() string {
	if ch.adapter().Acts != nil {
		ch.User = "" // who may act can change during an outage
	}
	data, _ := json.Marshal(ch)
	return id.Hash(string(data))
}
