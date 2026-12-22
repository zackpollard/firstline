// Package locker is an example of a secret store. It asks a server that keeps every secret in a
// locker with a number and a label.
package locker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

type room struct {
	client         integration.HTTP
	address, token string
}

// ask reads one answer. What went wrong is said in fixed words, because an error could hold the
// address and an answer could hold a secret.
func (r room) ask(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(r.address, "/")+path, nil)
	if err != nil {
		return errors.New("its address isn't valid")
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	res, err := r.client.Do(req)
	if err != nil {
		return errors.New("it didn't answer")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("it refused. Check the token and the number")
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errors.New("it gave an answer that makes no sense")
	}
	return nil
}

func (r room) Check(ctx context.Context) error {
	var me struct{ Name string }
	return r.ask(ctx, "/me", &me)
}

func (r room) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	var lockers []struct{ Number, Label string }
	if err := r.ask(ctx, "/lockers", &lockers); err != nil {
		return nil, err
	}
	var found []secretstores.StoreKey
	for _, l := range lockers {
		found = append(found, secretstores.StoreKey{Key: l.Number, Name: l.Label})
	}
	return found, nil
}

func (r room) Fetch(ctx context.Context, key string) (string, error) {
	var locker struct{ Secret string }
	err := r.ask(ctx, "/lockers/"+key, &locker)
	return locker.Secret, err
}

func Definition() secretstores.Definition {
	return secretstores.Definition{
		Info: integration.Info{
			Kind: "locker", Name: "Lockers", Description: "Secrets in lockers with a number.", Docs: "docs/integrations.md#secret-stores",
			Fields: []integration.Field{integration.Required("address", "Address", "url"), integration.Required("token", "Token", "secret")},
			Display: integration.Display{
				Key: &integration.Field{Name: "key", Label: "Number", Help: "The one on the door.", Type: "text", Required: true, Pattern: "^[0-9]+$"},
			},
		},
		Build: func(rt integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
			return room{rt.HTTP(), cfg["address"], cfg["token"]}, nil
		},
		Example:    map[string]string{"address": "https://lockers.example.invalid", "token": "private-value"},
		ExampleKey: "12", NotKeys: []string{"../12", "queue"},
	}
}
