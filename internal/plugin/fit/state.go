package fit

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"sync"
	"time"
)

// stateTime is how long something is kept after the last call that worked.
const stateTime = time.Hour

// states is what the code keeps between calls, such as a sign-in that's good for a while. It's only in memory, so
// it can be gone at any time. An update begins without any, because another version may keep something else.
type states struct {
	mu    sync.Mutex
	first json.RawMessage // whoever asks first gets it, whatever the settings are
	kept  map[stateKey]kept
}

type kept struct {
	state json.RawMessage
	until time.Time
}

// stateKey stands for a provider with its settings. With any other setting it's another login or another place,
// and nothing of the old one belongs there.
type stateKey [sha256.Size]byte

func keyOf(kind string, settings map[string]string) stateKey {
	raw, _ := json.Marshal([]any{kind, settings}) // texts are always JSON, in the order of their names
	return sha256.Sum256(raw)
}

// nothing says whether a state has nothing in it.
func nothing(state json.RawMessage) bool {
	return len(state) == 0 || string(state) == "{}" || string(state) == "null"
}

func (s *states) get(key stateKey, now time.Time) json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if first := s.first; first != nil {
		s.first = nil
		return first
	}
	if k := s.kept[key]; now.Before(k.until) {
		return k.state
	}
	return nil
}

// keep notes what a call that worked leaves. Of two at once it's what the later one does.
func (s *states) keep(key stateKey, state json.RawMessage, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.kept, func(_ stateKey, k kept) bool { return !now.Before(k.until) })
	if nothing(state) {
		delete(s.kept, key)
		return
	}
	if s.kept == nil {
		s.kept = map[stateKey]kept{}
	}
	s.kept[key] = kept{state, now.Add(stateTime)}
}

// drop forgets a state that a service said no to, unless another call has put a newer one there.
func (s *states) drop(key stateKey, state json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if bytes.Equal(s.kept[key].state, state) {
		delete(s.kept, key)
	}
}

func (s *states) forget(first json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.first, s.kept = first, nil
}
