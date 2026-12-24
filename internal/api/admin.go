package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Set at build time.
var Image = "ghcr.io/zackpollard/firstline:0.14.0"

type runbookBody struct {
	Slug       string   `json:"slug" minLength:"1" maxLength:"64"`
	Title      string   `json:"title" minLength:"1" maxLength:"200"`
	Body       string   `json:"body" maxLength:"100000"`
	Components []string `json:"components,omitempty"`
	Checks     []string `json:"checks,omitempty"`

	Draft     *bool      `json:"draft,omitempty" enum:"false" doc:"Send false to take a plugin's draft over. That needs updatedAt, and a person rather than a token."`
	UpdatedAt *time.Time `json:"updatedAt,omitempty" doc:"updatedAt of the runbook as you read it. If somebody saved it since, the answer is 409. Without it, you replace whatever is there."`
}

func (b *runbookBody) Resolve(_ huma.Context, at *huma.PathBuffer) (problems []error) {
	for i, glob := range b.Checks {
		problems = append(problems, pattern(at.With(fmt.Sprintf("checks[%d]", i)), glob)...)
	}
	return problems
}

type changeBody struct {
	Kind       string     `json:"kind" minLength:"1" maxLength:"50" example:"deploy"`
	Title      string     `json:"title" minLength:"1" maxLength:"300"`
	Body       string     `json:"body,omitempty" maxLength:"10000"`
	URL        string     `json:"url,omitempty" maxLength:"2000"`
	Components []string   `json:"components,omitempty"`
	Author     string     `json:"author,omitempty" maxLength:"200"`
	OccurredAt *time.Time `json:"occurredAt,omitempty"`
}

type secretInput struct {
	Name string `path:"name" pattern:"^[a-z0-9_]{1,64}$"`
	Body struct {
		Value string `json:"value" minLength:"1" maxLength:"20000"`
	}
}

type secretName struct {
	Name string `path:"name" pattern:"^[a-z0-9_]{1,64}$"`
}

type webhookBody struct {
	URL        string   `json:"url" format:"uri"`
	Components []string `json:"components,omitempty"`
	Internal   bool     `json:"internal,omitempty" doc:"Also send incidents that aren't public"`
}

type CreatedWebhook struct {
	Subscription domain.Subscription `json:"subscription"`
	Secret       string              `json:"secret" doc:"Signs each delivery. Shown once."`
}

type settingsInput struct {
	Section string `path:"section" enum:"statusPage,correlation,paging,responder,publish,retention"`
	Body    json.RawMessage
}

func (a *API) registerKnowledge() {
	a.registerMemories()
	handle(a, domain.RoleViewer, tagKnowledge, http.MethodGet, "/runbooks", "listRunbooks", "Runbooks", func(ctx context.Context, _ *None) ([]domain.Runbook, error) {
		return a.Store.Runbooks(ctx)
	})
	put := func(ctx context.Context, r domain.Runbook, b runbookBody) (*domain.Runbook, error) {
		if !slugPattern.MatchString(b.Slug) {
			return nil, domain.Invalid("slug", "use lowercase letters, numbers and single dashes")
		}
		r.Slug, r.Title, r.Body, r.Components, r.Checks = b.Slug, b.Title, b.Body, b.Components, b.Checks
		action := "runbook.save"
		if r.Draft && b.Draft != nil {
			// From here on it tells the responder what to do, so somebody has to have read it.
			if _, err := person(ctx); err != nil {
				return nil, err
			}
			if b.UpdatedAt == nil {
				return nil, domain.Invalid("updatedAt", "is needed to take a draft over, so that nobody takes over what they haven't read")
			}
			r.Draft, action = false, "runbook.adopt"
		}
		return &r, a.save(ctx, action, "runbook", func() string { return r.ID }, r.Title, r.Managed, func(ctx context.Context) error { return a.Store.PutRunbook(ctx, &r) })
	}
	handleEdit(a, domain.RoleResponder, tagKnowledge, http.MethodPost, "/runbooks", "createRunbook", "Add a runbook", func(ctx context.Context, in *Sent[runbookBody]) (*domain.Runbook, error) {
		return put(ctx, domain.Runbook{}, in.Body)
	})
	handleEdit(a, domain.RoleResponder, tagKnowledge, http.MethodPut, "/runbooks/{id}", "updateRunbook", "Change a runbook", func(ctx context.Context, in *ByIDSent[runbookBody]) (*domain.Runbook, error) {
		r, err := a.Store.Runbook(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if based := in.Body.UpdatedAt; based != nil && !based.Equal(r.UpdatedAt) {
			return nil, domain.Conflict("%s was saved since you opened it. Open it again, so that what was added isn't lost.", r.Title)
		}
		return put(ctx, r, in.Body)
	})
	handleEdit(a, domain.RoleResponder, tagKnowledge, http.MethodDelete, "/runbooks/{id}", "deleteRunbook", "Remove a runbook", func(ctx context.Context, in *ByID) (None, error) {
		r, err := a.Store.Runbook(ctx, in.ID)
		if err != nil {
			return None{}, err
		}
		return None{}, a.save(ctx, "runbook.delete", "runbook", func() string { return r.ID }, r.Title, r.Managed, func(ctx context.Context) error { return a.Store.DeleteRunbook(ctx, r.ID) })
	})
	handle(a, domain.RoleViewer, tagKnowledge, http.MethodGet, "/changes", "listChanges", "Deploys and other changes in the last 30 days", func(ctx context.Context, _ *None) ([]domain.Change, error) {
		now := a.Clock.Now()
		return a.Store.Changes(ctx, now.Add(-30*24*time.Hour), now.Add(time.Hour), 200)
	})
	// The role check can't express "changes tokens too", so this one does its own.
	handle(a, anyone, tagKnowledge, http.MethodPost, "/changes", "recordChange", "Record a deploy or other change", func(ctx context.Context, in *Sent[changeBody]) (*domain.Change, error) {
		p := auth.From(ctx)
		if p == nil || !p.Can(domain.RoleResponder) && (p.Token == nil || p.Token.Scope != domain.ScopeChanges) {
			return nil, domain.ErrForbidden
		}
		b := in.Body
		c := domain.Change{Kind: b.Kind, Title: b.Title, Body: b.Body, URL: b.URL, Components: b.Components, Author: b.Author}
		if b.OccurredAt != nil {
			c.OccurredAt = *b.OccurredAt
		}
		return &c, a.Store.InsertChange(ctx, &c)
	})
}

// Settings is every section, and which of them can only be changed in the config files.
type Settings struct {
	domain.Settings
	Managed map[string]bool `json:"managed" doc:"Sections owned by config files"`
}

func (a *API) settings(ctx context.Context) (Settings, error) {
	var out Settings
	var err error
	if out.Settings, err = a.Settings.Settings(ctx); err != nil {
		return out, err
	}
	sections, err := a.Store.ManagedSettings(ctx)
	out.Managed = map[string]bool{}
	for _, section := range sections {
		out.Managed[section] = true
	}
	return out, err
}

func (a *API) registerAdmin() {
	handle(a, domain.RoleViewer, tagAdmin, http.MethodGet, "/settings", "getSettings", "Settings with defaults filled in", func(ctx context.Context, _ *None) (out Settings, err error) {
		err = a.Store.View(ctx, func(ctx context.Context) error {
			out, err = a.settings(ctx)
			return err
		})
		return out, err
	})
	handleEdit(a, domain.RoleAdmin, tagAdmin, http.MethodPut, "/settings/{section}", "updateSettings", "Replace one section of the settings. What's left out goes back to its default", func(ctx context.Context, in *settingsInput) (Settings, error) {
		_, managed, err := a.Store.Setting(ctx, in.Section)
		if err != nil {
			return Settings{}, err
		}
		value, unknown, err := domain.SettingsSection(in.Section, in.Body, kinds)
		if err != nil {
			return Settings{}, err
		}
		if len(unknown) > 0 {
			// What another version left behind can stay while the rest of the section changes.
			stored, err := a.Settings.Settings(ctx)
			if err != nil {
				return Settings{}, err
			}
			left := stored.Unknown(kinds)
			for _, u := range unknown {
				if !slices.ContainsFunc(left, func(l *domain.UnknownKindError) bool { return *l == *u }) {
					return Settings{}, u
				}
			}
		}
		if err := a.save(ctx, "settings."+in.Section, "settings", func() string { return in.Section }, in.Section, managed, func(ctx context.Context) error { return a.Store.PutSetting(ctx, in.Section, value, false) }); err != nil {
			return Settings{}, err
		}
		return a.settings(ctx)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodGet, "/secrets", "listSecrets", "Names of stored secrets", func(ctx context.Context, _ *None) ([]string, error) { return a.Vault.Names(ctx) })
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodPut, "/secrets/{name}", "putSecret", "Store a secret", func(ctx context.Context, in *secretInput) (None, error) {
		return None{}, a.Vault.Put(ctx, actor(ctx), in.Name, in.Body.Value)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodDelete, "/secrets/{name}", "deleteSecret", "Forget a secret", func(ctx context.Context, in *secretName) (None, error) {
		return None{}, a.Vault.Delete(ctx, actor(ctx), in.Name)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodGet, "/audit", "listAudit", "Who changed what", func(ctx context.Context, in *beforeInput) ([]domain.AuditEntry, error) {
		return a.Store.Audit(ctx, in.Before, in.Limit)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodGet, "/subscriptions", "listSubscriptions", "Who hears about incidents", func(ctx context.Context, _ *None) ([]domain.Subscription, error) {
		return a.Subscribers.List(ctx)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodPost, "/webhooks", "createWebhook", "Send incident news to a URL", func(ctx context.Context, in *Sent[webhookBody]) (CreatedWebhook, error) {
		s, secret, err := a.Subscribers.AddWebhook(ctx, actor(ctx), in.Body.URL, in.Body.Components, in.Body.Internal)
		if err != nil {
			return CreatedWebhook{}, err
		}
		return CreatedWebhook{Subscription: *s, Secret: secret}, nil
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodDelete, "/subscriptions/{id}", "deleteSubscription", "Remove a subscriber or webhook", func(ctx context.Context, in *ByID) (None, error) {
		return None{}, a.Subscribers.Delete(ctx, actor(ctx), in.ID)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodGet, "/publish", "getPublishStatus", "How the static copies are doing", func(ctx context.Context, _ *None) ([]core.PublishTargetStatus, error) {
		return a.Publish.Status(ctx)
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodPost, "/publish", "publishNow", "Publish the static copies now", func(ctx context.Context, _ *None) (None, error) {
		return None{}, a.Publish.PublishNow(ctx)
	})
}

// StatusURL is where people find the public status page.
func (a *API) StatusURL() string {
	return a.Config.StatusPageURL().String()
}
