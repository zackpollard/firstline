package watchdog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	// pressEvery is how often presses are read while a page with an action is out.
	pressEvery = 3 * time.Second
	// answerWithin is how long the question whether to run an action can be answered.
	answerWithin = 5 * time.Minute
	// tellWithin is how long the outcome of an action is worth sending.
	tellWithin = time.Hour
)

// action is a command of the operator's that a button under a page runs. It's for what
// can't wait until Firstline is back, such as moving visitors away from its machine.
type action struct {
	Name        string        `yaml:"name"`
	Description string        `yaml:"description"`
	Command     []string      `yaml:"command"`
	Timeout     time.Duration `yaml:"timeout"`
}

// asked is an action that somebody pressed and has yet to confirm.
type asked struct {
	Action string    `json:"action"` // what its button sends
	Code   string    `json:"code"`   // only the question's own buttons know it
	At     time.Time `json:"at"`
}

// ran is an action that ran in this outage, and may have changed something.
type ran struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

// outcome is what's still to be said about an action, and where.
type outcome struct {
	Channel string    `json:"channel"`
	Text    string    `json:"text"`
	Again   string    `json:"again,omitempty"` // the action to offer with it
	At      time.Time `json:"at"`
	Next    time.Time `json:"next,omitzero"`
}

// checkActions completes the actions and says what's wrong with them. One whose program is
// missing is left out, because the watchdog still has to page.
func (c *settings) checkActions() error {
	if len(c.Actions) > 5 {
		return errors.New("a page has room for five actions")
	}
	names := map[string]bool{}
	for i := range c.Actions {
		a := &c.Actions[i]
		a.Timeout = cmp.Or(a.Timeout, time.Minute)
		if a.Name == "" || channels.Characters(a.Name) > 40 || strings.ContainsAny(a.Name, "\r\n") {
			return fmt.Errorf("action %d needs a name of at most 40 characters, which goes on its button", i+1)
		}
		switch {
		case names[a.Name]:
			return fmt.Errorf("two actions are called %q", a.Name)
		case channels.Characters(a.Description) > 500:
			return fmt.Errorf("the description of action %q is longer than 500 characters", a.Name)
		case a.Timeout < 0 || a.Timeout > 5*time.Minute:
			return fmt.Errorf("the timeout of action %q must be between 1s and 5m, because nothing is watched meanwhile", a.Name)
		case len(a.Command) == 0:
			return fmt.Errorf("action %q needs a command, as a list of the program and its arguments", a.Name)
		}
		names[a.Name] = true
	}
	c.Actions = slices.DeleteFunc(c.Actions, func(a action) bool {
		_, err := exec.LookPath(a.Command[0])
		if err != nil {
			c.skipped = append(c.skipped, fmt.Errorf("action %q can't start %q on this machine", a.Name, a.Command[0]))
		}
		return err != nil
	})
	if len(c.Actions) == 0 {
		return nil
	}
	offers := false
	for i, ch := range c.Channels {
		if acts := ch.adapter().Acts; acts != nil {
			if needs := acts(ch.config()); needs != "" {
				return fmt.Errorf("channel %d (%s) needs %s", i+1, ch.Kind, needs)
			}
			offers = true
		}
	}
	if !offers {
		return errors.New("actions need a channel that knows who pressed a button, such as telegram")
	}
	return nil
}

// buttons are the actions as a page offers them. An old page can't run anything in a later
// outage.
func (w *watch) buttons() []channels.WatchAction {
	var out []channels.WatchAction
	for _, a := range w.cfg.Actions {
		out = append(out, channels.WatchAction{Name: a.Name, Answer: "See the next message.", Data: w.data(a.Name)})
	}
	return out
}

// offers reports whether the channel's pages have the actions. While Firstline answers, it
// can do such things itself. But once it was gone, they stay until everything is back to normal.
func (w *watch) offers(ch channel) bool {
	return w.state.Offered && len(w.cfg.Actions) > 0 && ch.adapter().Acts != nil
}

func (w *watch) data(parts ...string) string {
	return w.state.Outage + "." + id.Hash("action\n" + strings.Join(parts, "\n"))[:16]
}

// answers are the buttons of the question that's open.
func (w *watch) answers() []channels.WatchAction {
	a := w.state.Asked
	if a == nil || !waiting(w.clk.Now(), a.At.Add(answerWithin), answerWithin) {
		return nil
	}
	// A restart may have changed the settings in the meantime.
	if !slices.ContainsFunc(w.buttons(), func(b channels.WatchAction) bool { return b.Data == a.Action }) {
		return nil
	}
	return []channels.WatchAction{
		{Name: "Yes, run it", Answer: "Running it now.", Data: w.data(a.Code, "yes")},
		{Name: "No", Answer: "Nothing was run.", Data: w.data(a.Code, "no")},
	}
}

// presses reads what people pressed. They can still run an action after acknowledging. In
// between polls, only channels with actions are asked.
func (w *watch) presses(ctx context.Context, between bool) {
	st := &w.state
	if st.Outage == "" || st.Over {
		return
	}
	w.tell(ctx)
	for _, ch := range w.cfg.Channels {
		d := st.Channels[ch.key()]
		if d == nil || (st.Acked || between) && !w.offers(ch) {
			continue
		}
		before := d.Offset
		if w.acknowledged(ctx, ch, d) && !st.Acked {
			st.Acked, st.Known = true, append(st.Known, d.Told...)
			st.retire()
			w.save()
			w.cancelObsolete(ctx)
		} else if d.Offset != before {
			w.save()
		}
	}
}

// pressed deals with a press on one of the buttons that were on offer, or on one of the open
// question's.
func (w *watch) pressed(ctx context.Context, ch channel, press channels.WatchPress, open []channels.WatchAction) {
	st := &w.state
	if open != nil {
		action := st.Asked.Action
		switch press.Data {
		case open[0].Data:
			st.Asked = nil
			w.run(ctx, ch, action, press.By)
			return
		case open[1].Data:
			st.Asked = nil
			w.save()
			return
		}
	}
	at := slices.IndexFunc(w.buttons(), func(b channels.WatchAction) bool { return b.Data == press.Data })
	if at < 0 {
		return
	}
	a := w.cfg.Actions[at]
	st.Asked = &asked{Action: press.Data, Code: id.Token(""), At: w.clk.Now()}
	w.save()
	text := "Run “" + a.Name + "”?"
	if a.Description != "" {
		text += "\n" + a.Description
	}
	if i := slices.IndexFunc(st.Ran, func(r ran) bool { return r.Name == a.Name }); i >= 0 {
		text += "\nIt already ran at " + clockTime(st.Ran[i].At) + "."
	}
	if err := w.say(ctx, ch, text, w.answers()); err != nil {
		w.log.Warn("Could not ask whether to run an action", "action", a.Name, "error", err)
	}
}

// run runs an action once and says what came of it. That it ran is saved first, so a crash
// can't run it again or hide that it may have. If the state can't be saved, it runs all the
// same: somebody confirmed it, and this may be their only way out.
func (w *watch) run(ctx context.Context, ch channel, button, by string) {
	at := slices.IndexFunc(w.buttons(), func(b channels.WatchAction) bool { return b.Data == button })
	if at < 0 {
		return
	}
	st, a := &w.state, w.cfg.Actions[at]
	before := slices.Clone(st.Ran)
	st.Ran = append(slices.DeleteFunc(st.Ran, func(r ran) bool { return r.Name == a.Name }), ran{a.Name, w.clk.Now()})
	st.Outcome = &outcome{Channel: ch.key(), Again: button, At: w.clk.Now(), Text: "The watchdog stopped while “" + a.Name + "” was running. Check what it did before you run it again."}
	w.save()
	w.log.Info("Running a watchdog action", "action", a.Name, "by", by, "channel", ch.Kind)

	said, err := execute(ctx, a)
	if ctx.Err() != nil {
		return // the watchdog is stopping, and says so when it's back
	}
	text, again := "Done: “"+a.Name+"”.", ""
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		text, again = fmt.Sprintf("“%s” took longer than %s and was stopped. Check what it did before you run it again.", a.Name, a.Timeout), button
	case err != nil:
		text, again = "“"+a.Name+"” failed: "+err.Error()+".", button
		if _, started := errors.AsType[*exec.ExitError](err); !started {
			st.Ran = before
		}
	}
	w.log.Info("A watchdog action ended", "action", a.Name, "error", err, "said", said)
	if said != "" {
		text += "\n" + said
	}
	st.Outcome.Text, st.Outcome.Again = text, again
	w.save()
	w.tell(ctx)
}

// tell sends the outcome of the last action until it arrives, also once the outage is over.
func (w *watch) tell(ctx context.Context) {
	o, now := w.state.Outcome, w.clk.Now()
	if o == nil || waiting(now, o.Next, w.cfg.Interval) {
		return
	}
	if at := slices.IndexFunc(w.cfg.Channels, func(ch channel) bool { return ch.key() == o.Channel }); at >= 0 {
		again := slices.DeleteFunc(w.buttons(), func(b channels.WatchAction) bool { return b.Data != o.Again })
		if err := w.say(ctx, w.cfg.Channels[at], o.Text, again); err != nil {
			more := waiting(now, o.At.Add(tellWithin), tellWithin)
			w.log.Warn("Could not say what came of an action", "outcome", o.Text, "again", more, "error", err)
			if more {
				o.Next = now.Add(w.cfg.Interval)
				w.save()
				return
			}
		}
	}
	w.state.Outcome = nil
	w.save()
}

// say sends a message that isn't a page.
func (w *watch) say(ctx context.Context, ch channel, text string, actions []channels.WatchAction) error {
	m := w.message(ch)
	m.Text, m.Actions = text, actions
	_, err := w.post(ctx, ch, m)
	return err
}

// left says which actions ran, for when everything is back to normal and they still count.
func (w *watch) left() string {
	var out strings.Builder
	for _, r := range w.state.Ran {
		out.WriteString(" “" + r.Name + "” ran at " + clockTime(r.At) + ", and that isn't undone by itself.")
	}
	return out.String()
}

func clockTime(t time.Time) string { return t.UTC().Format("15:04 UTC on 2 January") }

// execute returns the last line that the command wrote.
func execute(ctx context.Context, a action) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, a.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.Command[0], a.Command[1:]...) //nolint:gosec // the operator's own, from the watchdog's settings
	// What it needs to know comes in a file or in its arguments, not with the watchdog's own secrets.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "FIRSTLINE_") })
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var said tail
	cmd.Stdout, cmd.Stderr = &said, &said
	err := cmd.Run()
	switch {
	case ctx.Err() != nil && err != nil:
		err = ctx.Err()
	case errors.Is(err, exec.ErrWaitDelay): // it succeeded, and left a process holding its output
		err = nil
	}
	return said.line(), err
}

// tail keeps the end of what a command wrote.
type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	*t = append(*t, p...)
	*t = slices.Clone((*t)[max(0, len(*t)-4096):])
	return len(p), nil
}

func (t *tail) line() string {
	lines := strings.Split(strings.TrimSpace(redact.StoredText(strings.ToValidUTF8(string(*t), ""))), "\n")
	return channels.Clip(strings.TrimSpace(lines[len(lines)-1]), 300)
}
