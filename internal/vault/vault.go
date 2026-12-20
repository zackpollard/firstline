// Package vault reads settings with their defaults, and keeps secrets sealed.
package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

var generated = []string{core.SecretRunnerSigningKey, core.SecretVAPIDPrivateKey, core.SecretSetupToken}

type Vault struct {
	store *store.Store
	box   *secretbox.Box
	// fixed are secrets given in the environment; they win over stored ones.
	fixed map[string]string
}

var (
	_ core.SettingsReader = (*Vault)(nil)
	_ core.Secrets        = (*Vault)(nil)
)

func New(s *store.Store, box *secretbox.Box, fixed map[string]string) *Vault {
	return &Vault{store: s, box: box, fixed: fixed}
}

// Settings returns every section, with defaults for what was never set.
func (v *Vault) Settings(ctx context.Context) (domain.Settings, error) {
	s := domain.DefaultSettings()
	for key, target := range map[string]any{
		"statusPage": &s.StatusPage, "correlation": &s.Correlation, "paging": &s.Paging,
		"responder": &s.Responder, "publish": &s.Publish, "retention": &s.Retention,
	} {
		raw, _, err := v.store.Setting(ctx, key)
		if err != nil {
			return s, err
		}
		if raw == nil {
			continue
		}
		// Decoding over the defaults keeps them for fields added since it was saved.
		if err := json.Unmarshal(raw, target); err != nil {
			return s, fmt.Errorf("stored %s settings: %w", key, err)
		}
	}
	return s, nil
}

func sealContext(name string) string { return "secret/" + name }

func (v *Vault) Secret(ctx context.Context, name string) (string, error) {
	if value := v.fixed[name]; value != "" {
		return value, nil
	}
	sealed, err := v.store.SealedSecret(ctx, name)
	if err != nil || sealed == "" {
		return "", err
	}
	return v.box.Open(sealContext(name), sealed)
}

func (v *Vault) Ensure(ctx context.Context, name string, generate func() (string, error)) (string, error) {
	if value, err := v.Secret(ctx, name); err != nil || value != "" {
		return value, err
	}
	value, err := generate()
	if err != nil {
		return "", err
	}
	sealed, err := v.store.EnsureSealedSecret(ctx, name, v.box.Seal(sealContext(name), value))
	if err != nil {
		return "", err
	}
	return v.box.Open(sealContext(name), sealed)
}

// Names lists the secrets an operator may manage.
func (v *Vault) Names(ctx context.Context) ([]string, error) {
	names, err := v.store.SecretNames(ctx)
	if err != nil {
		return nil, err
	}
	for name, value := range v.fixed {
		if value != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(generated, n) })
	slices.Sort(names)
	return names, nil
}

func (v *Vault) Put(ctx context.Context, by domain.Actor, name, value string) error {
	if err := v.editable(name); err != nil {
		return err
	}
	return v.store.Tx(ctx, func(ctx context.Context) error {
		if err := v.store.PutSealedSecret(ctx, name, v.box.Seal(sealContext(name), value)); err != nil {
			return err
		}
		return v.store.AppendAudit(ctx, by, "secret.put", "secret", name, nil)
	})
}

func (v *Vault) Delete(ctx context.Context, by domain.Actor, name string) error {
	if err := v.editable(name); err != nil {
		return err
	}
	return v.store.Tx(ctx, func(ctx context.Context) error {
		if err := v.store.DeleteSecret(ctx, name); err != nil {
			return err
		}
		return v.store.AppendAudit(ctx, by, "secret.delete", "secret", name, nil)
	})
}

func (v *Vault) editable(name string) error {
	if slices.Contains(generated, name) {
		return domain.ErrForbidden
	}
	if v.fixed[name] != "" {
		return domain.Invalid("name", "is set in the environment, so change it there")
	}
	return nil
}
