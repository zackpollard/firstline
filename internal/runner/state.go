package runner

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

type state struct {
	ID      string                        `json:"id"`
	Seed    []byte                        `json:"privateKey"` // redact masks this name, should a tool ever read the file
	CoreKey ed25519.PublicKey             `json:"coreKey"`
	Seen    map[string]time.Time          `json:"seen"`
	Pending map[string]runnerproto.Result `json:"pending"`

	mu  sync.Mutex
	dir *os.File
}

func openState(dir string) (*state, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = d.Close()
		return nil, errors.New("cannot lock the runner data directory")
	}
	s := &state{dir: d, Seen: map[string]time.Time{}, Pending: map[string]runnerproto.Result{}}
	if err := s.load(); err != nil {
		_ = d.Close()
		return nil, err
	}
	return s, nil
}

func (s *state) load() error {
	path := filepath.Join(s.dir.Name(), "runner.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		s.Seed = private.Seed()
		return s.save()
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("runner.json must be a regular file with mode 0600")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, s) != nil || len(s.Seed) != ed25519.SeedSize || s.Seen == nil || s.Pending == nil ||
		(s.ID != "" && (!runnerproto.ValidID(s.ID) || len(s.CoreKey) != ed25519.PublicKeySize)) {
		return errors.New("invalid runner state")
	}
	return nil
}

func (s *state) save() error {
	f, err := os.CreateTemp(s.dir.Name(), ".runner-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err = json.NewEncoder(f).Encode(s); err == nil { //nolint:gosec // CreateTemp gives the file mode 0600. It has to hold the runner's own key.
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir.Name(), "runner.json")); err != nil {
		return err
	}
	return s.dir.Sync()
}

var errForged = errors.New("the call is not signed by the core this runner enrolled with")

// Persist a claim before anything on the host can change. An interrupted
// claim stays seen even if the runner never got to record the outcome.
// A call that can't be claimed but hasn't been seen before gets its refusal as a result.
func (s *state) claim(c runnerproto.Call, now time.Time) (bool, error) {
	if !c.Authentic(s.CoreKey, s.ID) {
		return false, errForged
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, deadline := range s.Seen {
		if now.After(deadline.Add(24 * time.Hour)) {
			delete(s.Seen, id)
		}
	}
	if _, ok := s.Seen[c.ID]; ok {
		return false, nil
	}
	if _, ok := s.Pending[c.ID]; ok {
		return false, nil
	}
	s.Seen[c.ID] = c.Deadline
	refuse := func(reason string) {
		s.Pending[c.ID] = runnerproto.Result{ID: c.ID, IsError: true, Output: reason}
	}
	if !c.Deadline.After(now) {
		refuse(fmt.Sprintf("The call arrived after its deadline, so it did not run. The deadline was %s and this host's clock says %s.",
			c.Deadline.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339)))
		return false, s.save()
	}
	if err := s.save(); err != nil {
		refuse("The runner could not save its state, so the call did not run: " + err.Error())
		return false, err
	}
	return true, nil
}

func (s *state) record(r runnerproto.Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Pending[r.ID] = r
	return s.save()
}

func (s *state) ack(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.Pending[id]; !ok {
		return nil
	}
	delete(s.Pending, id)
	return s.save()
}

func (s *state) pending() []runnerproto.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]runnerproto.Result, 0, len(s.Pending))
	for _, r := range s.Pending {
		out = append(out, r)
	}
	return out
}
