// Package onepassword reads fields of items through a 1Password Connect server.
//
// A service account needs no server, but there's no documented API for its token. 1Password's Go
// SDK is the only way, and it sends everything through http.DefaultClient, past the rules of
// integration.Runtime about where a request may go. It also runs a WebAssembly core that takes
// 20 MB in the binary and 170 MB of memory.
package onepassword

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

var (
	errToken   = errors.New("it refused the token. Check that it was made for this Connect server, and that nobody revoked it and it hasn't expired")
	errRefused = errors.New("it refused the request. Check that the server is up to date")
	errGone    = errors.New("the item is archived or deleted. Restore it in 1Password, or use another one")
	errOTP     = errors.New("that's a one-time password, and Firstline doesn't use those. Choose another field")
	errFile    = errors.New("that's a file, and Firstline can only use fields")
)

// level is one part of a key. It has the errors for a part that fits nothing, and for one that
// fits more than one.
type level struct{ none, several error }

var (
	vaults = level{
		errors.New("the token sees no such vault. Check the name, and which vaults the token was made for"),
		errors.New("more than one vault has that name. Use the vault's ID, which Test login shows"),
	}
	items = level{
		errors.New("there's no such item in the vault"),
		errors.New("more than one item in the vault has that title. Use the item's ID, which Test login shows"),
	}
	sections = level{
		errors.New("the item has no such section"),
		errors.New("more than one section of the item goes by that name. Use the section's ID, or rename one"),
	}
	fields = level{
		errors.New("the item has no such field"),
		errors.New("more than one field of the item goes by that name. Put the section before it, paste what 1Password copies as the field's secret reference, or rename one"),
	}
)

// thing is a vault, an item, a section, a field or a file. Each has an ID, and a name that isn't
// always called that.
type thing struct {
	ID, Name, Title, Label string
	State                  string // of an item
	Type, Value, Purpose   string // of a field
	Section                struct{ ID string }
}

func (t thing) called() string { return strings.TrimSpace(cmp.Or(t.Name, t.Title, t.Label)) }

// named says whether a part of a key is the thing's name. 1Password's secret references are
// case-insensitive.
func (t thing) named(part string) bool { return strings.EqualFold(t.called(), part) }

func (t thing) gone() bool { return t.State == "ARCHIVED" || t.State == "DELETED" }

type item struct {
	thing
	Sections, Fields, Files []thing
}

// pick finds what a part of a key means, by ID or by name. Neither goes first, because built-in
// fields have IDs that read like names: "hostname" is the field that people see as "server", and
// they may have added another one called hostname.
func (l level) pick(from []thing, part string) (thing, error) {
	if part == "" { // that isn't the name of everything without one
		return thing{}, l.none
	}
	var found []thing
	for _, t := range from {
		if strings.EqualFold(t.ID, part) || t.named(part) {
			found = append(found, t)
		}
	}
	switch len(found) {
	case 0:
		return thing{}, l.none
	case 1:
		return found[0], nil
	}
	return thing{}, l.several
}

type server struct {
	client         integration.HTTP
	address, token string
	vaults         []thing
}

// get reads one answer. The API has no pages for vaults and items, so an answer has all of them.
func (s *server) get(ctx context.Context, path string, missing error, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, secretstores.Root(s.address, "/v1")+"/v1/vaults"+path, nil)
	if err != nil {
		return secretstores.ErrOther
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	return secretstores.Ask(s.client, req, out, func(status int, answer []byte) error {
		var said struct{ Message string }
		if json.Unmarshal(answer, &said) != nil || said.Message == "" {
			return secretstores.ErrOther
		}
		switch status {
		case http.StatusUnauthorized:
			return errToken
		case http.StatusForbidden, http.StatusNotFound:
			return missing
		}
		return errRefused
	})
}

// Check reads which vaults the token sees, unless that's known already.
func (s *server) Check(ctx context.Context) error {
	if s.vaults != nil {
		return nil
	}
	var found []thing
	if err := s.get(ctx, "", secretstores.ErrOther, &found); err != nil {
		return err
	}
	s.vaults = append([]thing{}, found...)
	return nil
}

func (s *server) items(ctx context.Context, vault thing) ([]thing, error) {
	var found []thing
	err := s.get(ctx, "/"+vault.ID+"/items", vaults.none, &found)
	return found, err
}

// List returns items instead of their fields. Those come only with their values, one item at a
// time, and 1Password would report every item as used. Every answer has a limit, but there's one
// for each vault, and the vault's name is in all of its keys. So the list has a limit too.
func (s *server) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	if err := s.Check(ctx); err != nil {
		return nil, err
	}
	var out []secretstores.StoreKey
	size := 0
	inVault := parts(s.vaults)
	for _, v := range s.vaults {
		all, err := s.items(ctx, v)
		if err != nil {
			return nil, err
		}
		all = slices.DeleteFunc(all, thing.gone)
		inItem := parts(all)
		for _, i := range all {
			k := secretstores.StoreKey{Key: inVault(v) + "/" + inItem(i) + "/"}
			if name := v.called() + "/" + i.called(); k.Key != name+"/" {
				k.Name = name
			}
			if size += 100 + len(k.Key) + len(k.Name); size > mostListed {
				return nil, secretstores.ErrLarge
			}
			out = append(out, k)
		}
	}
	return out, nil
}

var (
	looksLikeID = regexp.MustCompile(`^[a-z0-9]{26}$`)
	fits        = regexp.MustCompile(`^[^/?"\r\n]+$`)
)

// mostListed is about how much memory a list may take. That's more than 40,000 items.
const mostListed = 8 << 20

// parts says how to write each of some things in a key: by its name, or by its ID when the name
// doesn't fit in a key or isn't the only one.
func parts(among []thing) func(thing) string {
	count := map[string]int{}
	for _, t := range among {
		count[strings.ToLower(t.called())]++
	}
	return func(t thing) string {
		if name := t.called(); fits.MatchString(name) && !looksLikeID.MatchString(name) && count[strings.ToLower(name)] == 1 {
			return name
		}
		return t.ID
	}
}

// plain leaves out what 1Password copies around a reference, and the spaces around each part.
func plain(key string) string {
	part := strings.Split(strings.TrimPrefix(strings.Trim(key, `"`), "op://"), "/")
	for i := range part {
		part[i] = strings.TrimSpace(part[i])
	}
	return strings.Join(part, "/")
}

func (s *server) Fetch(ctx context.Context, key string) (string, error) {
	if err := s.Check(ctx); err != nil {
		return "", err
	}
	part := strings.Split(plain(key), "/")
	vault, err := vaults.pick(s.vaults, part[0])
	if err != nil {
		return "", err
	}
	id := part[1]
	if !looksLikeID.MatchString(id) { // with an ID, it works in a vault that's too large to list
		all, err := s.items(ctx, vault)
		if err != nil {
			return "", err
		}
		found, err := items.pick(slices.DeleteFunc(slices.Clone(all), thing.gone), id)
		if _, old := items.pick(all, id); errors.Is(err, items.none) && !errors.Is(old, items.none) {
			return "", errGone
		}
		if err != nil {
			return "", err
		}
		id = found.ID
	}
	var i item
	if err := s.get(ctx, "/"+vault.ID+"/items/"+id, items.none, &i); err != nil {
		return "", err
	}
	if i.gone() {
		return "", errGone
	}
	f, err := i.field(part[2:])
	if err == nil && f.Type == "OTP" {
		return "", errOTP // its value is what makes every code
	}
	return f.Value, err
}

// field finds a field by its section, if the key has one, and its name. Without a section, only the
// nearest fields with that name count, because there's no other way to write the item's own. One
// further away with that ID still counts, so that pick refuses the key.
func (i item) field(part []string) (thing, error) {
	name := part[len(part)-1]
	var other func(thing) bool // than what the key can mean
	if len(part) > 1 {
		section, err := sections.pick(i.Sections, part[0])
		if err != nil {
			return thing{}, err
		}
		other = func(f thing) bool { return f.Section.ID != section.ID }
	} else {
		distance := i.distance()
		nearest := inSection
		for _, f := range i.Fields {
			if f.named(name) {
				nearest = min(nearest, distance(f))
			}
		}
		other = func(f thing) bool { return f.named(name) && distance(f) > nearest }
	}
	f, err := fields.pick(slices.DeleteFunc(slices.Clone(i.Fields), other), name)
	if _, no := fields.pick(i.Files, name); errors.Is(err, fields.none) && no == nil {
		err = errFile
	}
	return f, err
}

const (
	login     = iota // the username, password and notes, which 1Password marks
	builtIn          // in every item of its kind, and in no section
	added            // by somebody who chose no section. 1Password puts it in one without a label
	inSection        // that people see
)

// distance says how near a field is to somebody who names no section.
func (i item) distance() func(thing) int {
	labelled := map[string]bool{}
	for _, s := range i.Sections {
		if s.called() != "" {
			labelled[s.ID] = true
		}
	}
	return func(f thing) int {
		switch {
		case f.Purpose != "":
			return login
		case f.Section.ID == "":
			return builtIn
		case !labelled[f.Section.ID]:
			return added
		}
		return inSection
	}
}

func Definition() secretstores.Definition {
	return secretstores.Definition{
		Info: integration.Info{
			Kind: "onepassword", Name: "1Password", Description: "The vaults you choose, through your own 1Password Connect server.", Docs: "docs/responder.md#secrets-in-1password",
			Fields: []integration.Field{
				{Name: "address", Label: "Address", Help: "Your Connect server's, such as http://connect.example.com:8080.", Type: "url", Required: true, Pattern: `^[^?#]*$`},
				integration.Required("token", "Access token", "secret"),
			},
			Display: integration.Display{
				Key: &integration.Field{
					Name: "key", Label: "Secret reference", Type: "text", Required: true, Pattern: `^"?(op://)?[^/?"]*[^/?"\s][^/?"]*(/[^/?"]*[^/?"\s][^/?"]*){2,3}"?$`,
					Help: "Vault, item and field, such as Firstline/Queue/password. A section can go before the field. What 1Password copies as a secret reference works too. Use an ID for a name that has a slash, a question mark or a quote in it, and for one that two things share.",
				},
				Guide: &integration.Guide{
					Steps: []integration.Step{
						{Say: "In 1Password, make a vault that holds only what Firstline needs. A Connect server can't read your Personal, Private, Employee or Shared vault."},
						{Say: "If you have no Connect server yet, create one under **Developer** on 1Password.com and [run it](https://www.1password.dev/connect/get-started) where Firstline can reach it. If you have one, give it access to the vault."},
						{Say: "Create an access token for Firstline that can read this vault and nothing else. You can do that on the server's page on 1Password.com, or with 1Password's command.", Code: &integration.Code{
							Label: "Create the token", Text: "op connect token create Firstline --server 'My server' --vault Firstline,r",
						}},
						{Say: "Enter the server's address and the token here."},
					},
					Test: integration.Step{Say: "Save it and press **Test login**. That lists the items the token sees. To use one, add the name of a field, such as password."},
					Notes: []integration.Step{
						{Say: "A service account doesn't work here. 1Password's library for it makes its own connections, and Firstline couldn't hold those to its rules about addresses."},
					},
				},
			},
		},
		Build: func(rt integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
			if strings.HasPrefix(cfg["token"], "ops_") {
				return nil, integration.Invalid("token", "that's the token of a service account. Firstline needs one that was made for a Connect server")
			}
			return &server{client: rt.HTTP(), address: cfg["address"], token: cfg["token"]}, nil
		},
		Plain:      plain,
		Example:    map[string]string{"address": "https://connect.example.invalid", "token": "private-value"},
		ExampleKey: "op://Firstline/Queue/password",
		NotKeys:    []string{"Queue/password", "op://Queue/password", "Firstline/Queue//password", "Firstline/Queue/ ", "Firstline/Queue/ /password", " /Queue/password", "Firstline/Queue/a/b/password", "op://Firstline/Queue/code?attribute=otp"},
	}
}
