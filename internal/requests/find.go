package requests

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

const (
	mostFound   = 20
	mostLeftOut = 100
	longestName = 120
)

// Found is what a search among the keys of a store turned up. The names are text from outside:
// anybody who can write to the store chose them.
type Found struct {
	Store string     `json:"store"`
	Keys  []FoundKey `json:"keys"`
	// LeftOut is how many match that can't be shown in full, and More how many others match.
	More    int `json:"more,omitempty"`
	LeftOut int `json:"leftOut,omitempty"`
}

type FoundKey struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
	// Begins means that this is only how the key begins.
	Begins bool `json:"begins,omitempty"`
}

// Gives reports whether a key is this one, or begins like it.
func (k FoundKey) Gives(key string) bool {
	return key == k.Key || k.Begins && strings.HasPrefix(key, k.Key)
}

// Asking lists the stores whose keys the responder may ask for.
func (v Settings) Asking() []SecretStore {
	return slices.DeleteFunc(slices.Clone(v.Stores), func(st SecretStore) bool {
		_, _, err := v.asking(st.Name)
		_, unknown := kindOf(st.Kind)
		return err != nil || unknown != nil
	})
}

// AskingVersion is what a search in a store and an approval of one of its keys rest on. A Stopped
// error is for a store that doesn't let the responder ask for its keys.
func (v Settings) AskingVersion(store string) (string, error) {
	_, version, err := v.asking(store)
	return version, err
}

// KeyHelp says what the keys of a store look like. If plugin isn't empty, these are the words of that plugin.
func (st SecretStore) KeyHelp() (help, plugin string) {
	d, err := kindOf(st.Kind)
	if err != nil {
		return "", ""
	}
	return d.Name + ". " + d.Display.Key.Help, owner(st.Kind)
}

// Find searches the names of a store's keys for all the words in a text. It reads no value. The
// store has to be set up the way it was when the call was made.
func (s Service) Find(ctx context.Context, call domain.ToolCall, store, text, version string) (Found, error) {
	none := Found{}
	v, err := s.Load(ctx)
	if err != nil {
		return none, errors.New("could not load the store's settings")
	}
	if now, err := v.AskingVersion(store); err != nil {
		return none, err
	} else if now != version {
		return none, Stopped("the settings of the store " + store + " changed since this was asked for")
	}
	st, err := s.open(ctx, v, store)
	if err != nil {
		return none, fmt.Errorf("could not open store %s: %w", store, err)
	}
	defer s.close(st)
	if err := s.DB.AppendAudit(ctx, call.Actor, "store.search", "store", store, store, map[string]string{"call": call.ID, "text": text}); err != nil {
		return none, errors.New("could not record the search")
	}
	ctx, cancel := context.WithTimeout(ctx, storeTime)
	defer cancel()
	all, err := st.List(ctx)
	if err != nil {
		return none, fmt.Errorf("could not search store %s: %w", store, integration.Conceal(err, st.login...))
	}
	return search(st.kind, store, all, text), nil
}

func search(kind secretstores.Definition, store string, all []secretstores.StoreKey, text string) Found {
	words := strings.Fields(strings.ToLower(text))
	hits := slices.DeleteFunc(slices.Clone(all), func(k secretstores.StoreKey) bool {
		in := strings.ToLower(k.Key + " " + k.Name)
		return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) })
	})
	slices.SortFunc(hits, func(a, b secretstores.StoreKey) int {
		return cmp.Or(cmp.Compare(cmp.Or(a.Name, a.Key), cmp.Or(b.Name, b.Key)), cmp.Compare(a.Key, b.Key))
	})
	found := Found{Store: store, Keys: []FoundKey{}}
	for i, k := range hits {
		// Masking takes a while, and a word can be in tens of thousands of keys.
		if len(found.Keys) == mostFound || found.LeftOut == mostLeftOut {
			found.More = len(hits) - i
			break
		}
		hit := FoundKey{Key: k.Key, Name: shortName(k.Name), Begins: kind.CheckKey(k.Key) != nil}
		if !runnerproto.ShowableKey(k.Key) || k.Key == "" || masked(hit) {
			found.LeftOut++
		} else {
			found.Keys = append(found.Keys, hit)
		}
	}
	return found
}

// shortName makes what people call a key fit to show to a person who approves it.
func shortName(name string) string {
	name = domain.Visible(redact.StoredText(strings.Join(strings.Fields(name), " ")))
	if r := []rune(name); len(r) > longestName {
		name = string(r[:longestName-1]) + "…"
	}
	return name
}

// masked reports whether a key would lose something where credentials are masked. It couldn't be
// asked for by what's left.
func masked(k FoundKey) bool {
	raw, err := json.Marshal(k)
	if err != nil {
		return true
	}
	text, err := redact.JSON(raw)
	var kept FoundKey
	return err != nil || json.Unmarshal([]byte(redact.StoredText(text)), &kept) != nil || kept != k || redact.Secrets(k.Key) != k.Key
}
