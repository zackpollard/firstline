package watchdog

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/id"
)

const pagingProblem = "Firstline cannot deliver pages"

type state struct {
	Since    map[string]time.Time `json:"since"`
	Outage   string               `json:"outage,omitempty"`
	Acked    bool                 `json:"acked,omitempty"`
	Channels map[string]*delivery `json:"channels"`
}

type delivery struct {
	Next       time.Time `json:"next"`
	Receipt    string    `json:"receipt,omitempty"`
	Offset     int64     `json:"offset,omitempty"`
	Recovering bool      `json:"recovering,omitempty"`
	Recovered  bool      `json:"recovered,omitempty"`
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
		return st, errors.New("could not decode watchdog state")
	}
	return st, nil
}

func (w *watch) save() error {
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

func (w *watch) reconcile(ctx context.Context, issues map[string]time.Time) error {
	st := &w.state
	now := w.clk.Now()
	var problem string
	for _, key := range slices.Sorted(maps.Keys(issues)) {
		if prior, ok := st.Since[key]; ok && prior.Before(issues[key]) {
			issues[key] = prior
		}
		after := w.cfg.After
		if key == pagingProblem {
			after = w.cfg.PagingAfter
		}
		if now.Sub(issues[key]) >= after {
			problem = key
		}
	}
	if len(issues) == 0 && len(st.Since) == 0 && st.Outage == "" {
		return nil
	}
	// A new outage after a healthy poll needs a fresh acknowledgement,
	// even if a previous recovery could not reach every provider.
	if len(issues) > 0 && len(st.Since) == 0 && st.Outage != "" {
		*st = state{}
	}
	st.Since = issues
	if st.Outage == "" {
		if problem == "" {
			return w.save()
		}
		st.Outage = id.New("out")
		st.Channels = map[string]*delivery{}
	}
	recovered := len(issues) == 0
	if !recovered && !st.Acked {
		for _, ch := range w.cfg.Channels {
			if d := st.Channels[ch.key()]; d != nil && w.acknowledged(ctx, ch, d) {
				st.Acked = true
				break
			}
		}
	}
	if err := w.save(); err != nil {
		return err
	}
	complete := true
	for _, ch := range w.cfg.Channels {
		key := ch.key()
		d := st.Channels[key]
		if d == nil {
			if recovered || st.Acked || problem == "" {
				continue
			}
			d = &delivery{}
			st.Channels[key] = d
		}
		if st.Acked || recovered {
			if d.Receipt != "" {
				if !w.cancel(ctx, ch, d.Receipt) {
					complete = false
				} else {
					d.Receipt = ""
					if err := w.save(); err != nil {
						return err
					}
				}
			}
			if !recovered || d.Recovered {
				continue
			}
			if d.Recovering && now.Before(d.Next) {
				complete = false
				continue
			}
		} else if problem == "" || now.Before(d.Next) || d.Receipt != "" {
			continue
		}
		// Reserve the interval on disk before contacting the provider. A crash
		// with an unknown outcome must not cause an immediate duplicate page.
		d.Next = now.Add(w.cfg.Repeat)
		d.Recovering = recovered
		if err := w.save(); err != nil {
			return err
		}
		message := problem
		if recovered {
			message = "Firstline is back to normal."
		}
		receipt, err := w.send(ctx, ch, message, recovered)
		if err != nil {
			complete = false
			d.Recovered = false
			d.Next = now.Add(w.cfg.Interval)
			w.log.Warn("Watchdog delivery failed", "kind", ch.Kind)
		} else {
			d.Recovered = recovered
			d.Recovering = false
			if receipt != "" {
				d.Receipt = receipt
			}
		}
		if err := w.save(); err != nil {
			return err
		}
	}
	if recovered && complete {
		w.state = state{}
		return w.save()
	}
	return nil
}

func (ch channel) key() string {
	data, _ := json.Marshal(ch)
	return id.Hash(string(data))
}
