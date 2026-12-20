package configfile

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func (a *apply) policyRules(ctx context.Context) error {
	rows, err := a.Store.PolicyRules(ctx)
	if err != nil {
		return err
	}
	var managed, console, desired []domain.PolicyRule
	for _, r := range rows {
		if !r.Managed {
			console = append(console, r)
			continue
		}
		r.ID, r.Position, r.CreatedAt, r.UpdatedAt = "", 0, time.Time{}, time.Time{}
		managed = append(managed, r)
	}
	for _, x := range a.policies {
		r := x.v.rule()
		if r.Tools == nil {
			r.Tools = []string{}
		}
		if r.Classes == nil {
			r.Classes = []domain.ToolClass{}
		}
		if r.Runners == nil {
			r.Runners = []string{}
		}
		if r.Components == nil {
			r.Components = []string{}
		}
		if r.Args == nil {
			r.Args = map[string]string{}
		}
		desired = append(desired, r)
	}
	if reflect.DeepEqual(desired, managed) {
		return nil
	}
	a.rulesPlan("policy rules", len(managed), len(desired))
	return a.Store.ReplacePolicyRules(ctx, append(desired, console...))
}

func (a *apply) knowledge(ctx context.Context) error {
	rows, err := a.Store.Runbooks(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(r domain.Runbook) string { return r.Slug })
	for _, x := range a.books {
		v := x.v
		old := existing[v.Slug]
		r := old
		r.Title, r.Body, r.Slug, r.Managed = v.Title, v.Body, v.Slug, true
		r.Components, r.Checks = append([]string{}, v.Components...), append([]string{}, v.Checks...)
		if a.change("runbook "+v.Slug, r.ID, old.Managed, !reflect.DeepEqual(old, r)) {
			if err := a.Store.PutRunbook(ctx, &r); err != nil {
				return err
			}
		}
		delete(existing, r.Slug)
	}
	for _, r := range existing {
		if !r.Managed {
			continue
		}
		if a.remove("runbook "+r.Slug, r.ID, false) {
			err = a.Store.DeleteRunbook(ctx, r.ID)
		} else {
			r.Managed = false
			err = a.Store.PutRunbook(ctx, &r)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) sectionsAndSettings(ctx context.Context) error {
	for _, key := range []string{"correlation", "paging", "statusPage", "responder", "publish", "retention"} {
		current, managed, err := a.Store.Setting(ctx, key)
		if err != nil {
			return err
		}
		label := "settings " + key
		if value, ok := a.settings[key]; ok {
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			name := key
			if current == nil {
				name = ""
			}
			if a.change(label, name, managed, !bytes.Equal(current, raw)) {
				err = a.Store.PutSetting(ctx, key, value, true)
				if err != nil {
					return err
				}
			}
		} else if managed {
			if a.remove(label, key, false) {
				err = a.Store.ConfigRemoveSetting(ctx, key)
			} else {
				err = a.Store.PutSetting(ctx, key, current, false)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}
