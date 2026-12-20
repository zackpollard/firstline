package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

const userCols = `id, email, name, role, password_hash, oidc_subject, role_from_sso, timezone, hours, disabled, managed, managed_fields, created_at, updated_at, last_login_at`

func scanUser(r scanner) (u domain.User, err error) {
	err = r.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.PasswordHash, &u.OIDCSubject, &u.RoleFromSSO, &u.Timezone, jsonCol{&u.Hours}, &u.Disabled, &u.Managed, jsonCol{&u.ManagedFields},
		timeCol{&u.CreatedAt}, timeCol{&u.UpdatedAt}, timePtrCol{&u.LastLoginAt})
	u.HasPassword, u.SSOLinked = u.PasswordHash != "", u.OIDCSubject != nil
	return u, err
}

func (s *Store) Users(ctx context.Context) ([]domain.User, error) {
	return all(ctx, s, scanUser, `SELECT `+userCols+` FROM users ORDER BY name, id`)
}

func (s *Store) User(ctx context.Context, userID string) (domain.User, error) {
	return one(ctx, s, scanUser, `SELECT `+userCols+` FROM users WHERE id = ?`, userID)
}

// UserByEmail ignores case; emails are stored in lower case.
func (s *Store) UserByEmail(ctx context.Context, email string) (domain.User, error) {
	return one(ctx, s, scanUser, `SELECT `+userCols+` FROM users WHERE email = ?`, strings.ToLower(email))
}

func (s *Store) UserByOIDCSubject(ctx context.Context, subject string) (domain.User, error) {
	return one(ctx, s, scanUser, `SELECT `+userCols+` FROM users WHERE oidc_subject = ?`, subject)
}

func (s *Store) CountUsers(ctx context.Context) (int64, error) {
	return one(ctx, s, scanInt64, `SELECT COUNT(*) FROM users`)
}

// PutUser always moves updated_at forward, also within one millisecond, so that
// an edit made from an older copy can be told apart.
func (s *Store) PutUser(ctx context.Context, u *domain.User) error {
	now := s.clock.Now()
	if !now.After(u.UpdatedAt) {
		now = u.UpdatedAt.Add(time.Millisecond)
	}
	if u.ID == "" {
		u.ID, u.CreatedAt = id.New("usr"), now
	}
	if u.Timezone == "" {
		u.Timezone = "UTC"
	}
	u.Email, u.UpdatedAt = strings.ToLower(u.Email), now
	_, err := s.exec(ctx, `INSERT INTO users (`+userCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET email = excluded.email, name = excluded.name, role = excluded.role, password_hash = excluded.password_hash,
			oidc_subject = excluded.oidc_subject, role_from_sso = excluded.role_from_sso, timezone = excluded.timezone, hours = excluded.hours, disabled = excluded.disabled,
			managed = excluded.managed, managed_fields = excluded.managed_fields, updated_at = excluded.updated_at`,
		u.ID, u.Email, u.Name, string(u.Role), u.PasswordHash, u.OIDCSubject, u.RoleFromSSO, u.Timezone, asJSON(u.Hours), u.Disabled, u.Managed, asJSON(u.ManagedFields),
		ms(u.CreatedAt), ms(u.UpdatedAt), msPtr(u.LastLoginAt))
	return err
}

func (s *Store) TouchUserLogin(ctx context.Context, userID string, at time.Time) error {
	return s.execOne(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, ms(at), userID)
}

// CheckUserRemoval says what still needs a person whom someone wants to delete. Rota
// members and policy targets are stored in JSON, without foreign keys, so the caller holds
// the same lock as edits to those.
func (s *Store) CheckUserRemoval(ctx context.Context, user domain.User) error {
	pages, err := all(ctx, s, scanInt64, `SELECT DISTINCT i.number FROM page_deliveries d JOIN pages p ON p.id=d.page_id
 JOIN incidents i ON i.id=p.incident_id WHERE d.user_id=? AND `+pageWaiting+` ORDER BY i.number`, user.ID)
	if err != nil {
		return err
	}
	if len(pages) > 0 {
		return domain.Conflict("Acknowledge the page for incident #%d before deleting %s.", pages[0], user.Name)
	}
	rotas, err := s.Rotas(ctx)
	if err != nil {
		return err
	}
	overrides, err := s.RotaOverrides(ctx, s.clock.Now())
	if err != nil {
		return err
	}
	var uses []string
	for _, r := range rotas {
		if slices.Contains(r.Members, user.ID) || slices.ContainsFunc(overrides, func(o domain.RotaOverride) bool { return o.UserID == user.ID && o.RotaID == r.ID }) {
			uses = append(uses, "rota "+r.Name)
		}
	}
	policies, err := s.EscalationPolicies(ctx)
	if err != nil {
		return err
	}
	for _, p := range policies {
		if p.Pages(domain.PageTarget{Kind: "user", ID: user.ID}) {
			uses = append(uses, "escalation policy "+p.Name)
		}
	}
	owned, err := all(ctx, s, scanInt64, `SELECT number FROM incidents WHERE status <> 'resolved' AND owner_kind='user' AND owner_id=? ORDER BY number`, user.ID)
	if err != nil {
		return err
	}
	for _, number := range owned {
		uses = append(uses, fmt.Sprintf("incident #%d", number))
	}
	if len(uses) > 0 {
		return domain.Conflict("Remove %s from %s before deleting their account.", user.Name, strings.Join(uses, ", "))
	}
	return nil
}

func (s *Store) DeleteUser(ctx context.Context, userID string) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if s.Replicated() {
			if _, err := one(ctx, s, scanString, `SELECT id FROM users WHERE id=? FOR UPDATE`, userID); err != nil {
				return err
			}
		}
		if err := s.checkDeliveries(ctx, "user_id", userID); err != nil {
			return err
		}
		// Deleting the owner also deletes the receipt needed for cancellation.
		repeating, err := one(ctx, s, scanBool, `SELECT EXISTS(SELECT 1 FROM page_deliveries
 WHERE user_id=? AND cancel_token_enc<>'')`, userID)
		if err != nil {
			return err
		}
		if repeating {
			return domain.Conflict("Firstline is still stopping repeated pages for this account. Try again shortly.")
		}
		return s.execOne(ctx, `DELETE FROM users WHERE id = ?`, userID)
	})
}
