package auth

import (
	"context"
	"net/mail"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

func publicUser(u domain.User) *domain.User {
	u.HasPassword, u.SSOLinked = u.PasswordHash != "", u.OIDCSubject != nil
	u.PasswordHash, u.OIDCSubject = "", nil
	return &u
}

func newUser(in domain.User) (domain.User, error) {
	u := domain.User{Email: in.Email, Name: in.Name, Role: in.Role, Timezone: in.Timezone, Hours: in.Hours}
	if u.Timezone == "" {
		u.Timezone = "UTC"
	}
	err := validateUser(&u)
	return u, err
}

func validateUser(u *domain.User) error {
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	u.Name = strings.TrimSpace(u.Name)
	if a, err := mail.ParseAddress(u.Email); err != nil || a.Address != u.Email || len(u.Email) > 254 {
		return domain.Invalid("email", "enter a valid email address")
	}
	if err := checkName(u.Name); err != nil {
		return err
	}
	if !u.Role.Valid() {
		return domain.Invalid("role", "choose viewer, responder or admin")
	}
	// "Local" is whatever the server it runs on happens to use.
	if _, err := time.LoadLocation(u.Timezone); err != nil || u.Timezone == "" || u.Timezone == "Local" {
		return domain.Invalid("timezone", "enter a known time zone")
	}
	for _, w := range u.Hours {
		if len(w.Days) == 0 {
			return domain.Invalid("hours", "choose at least one day for each window")
		}
		var seen [7]bool
		for _, d := range w.Days {
			if d < 0 || d > 6 || seen[d] {
				return domain.Invalid("hours", "use each day from 0 to 6 at most once per window")
			}
			seen[d] = true
		}
		if !validTime(w.Start) || (w.End != "24:00" && !validTime(w.End)) {
			return domain.Invalid("hours", "use HH:MM times, with 24:00 allowed only as an end time")
		}
	}
	return nil
}

func checkName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsFunc(name, unicode.IsControl) {
		return domain.Invalid("name", "use between 1 and 100 characters, on one line")
	}
	return nil
}

func validTime(t string) bool {
	_, err := time.Parse("15:04", t)
	return len(t) == 5 && err == nil
}

func (s *Service) CreateUser(ctx context.Context, by domain.Actor, user domain.User, password string) (*domain.User, error) {
	if err := s.authorize(ctx, by, ""); err != nil {
		return nil, err
	}
	if err := s.fresh(ctx); err != nil {
		return nil, err
	}
	u, err := newUser(user)
	if err != nil {
		return nil, err
	}
	if password != "" {
		u.PasswordHash, err = hashPassword(ctx, password)
		if err != nil {
			return nil, err
		}
	}
	err = s.adminTx(ctx, by, func(ctx context.Context) error {
		return s.saveUser(ctx, by, "user.create", &u)
	})
	if err != nil {
		return nil, err
	}
	return publicUser(u), nil
}

func (s *Service) saveUser(ctx context.Context, by domain.Actor, action string, u *domain.User) error {
	if err := s.store.PutUser(ctx, u); err != nil {
		return err
	}
	return s.store.AppendAudit(ctx, by, action, "user", u.ID, u.Name, nil)
}

func (s *Service) usableAdmin(u domain.User) bool {
	issuer := s.deps.Config.OIDC.Issuer
	linked := issuer != "" && u.OIDCSubject != nil && strings.HasPrefix(*u.OIDCSubject, issuer+"#")
	return u.Role == domain.RoleAdmin && !u.Disabled && (u.PasswordHash != "" || linked)
}

func (s *Service) keepAdmin(ctx context.Context, before, after domain.User) error {
	if !s.usableAdmin(before) || s.usableAdmin(after) {
		return nil
	}
	ok, err := s.store.HasOtherAdmin(ctx, before.ID, s.deps.Config.OIDC.Issuer)
	if err != nil {
		return err
	}
	if !ok {
		return domain.Conflict("%s is the last enabled admin who can sign in. Give another admin access first.", before.Name)
	}
	return nil
}

// UpdateUser writes back a user the caller read and changed. It refuses when the
// row has changed since then, because an old copy could restore a role that an
// admin or the sign-on provider has just taken away.
func (s *Service) UpdateUser(ctx context.Context, by domain.Actor, user domain.User) (*domain.User, error) {
	return s.updateUser(ctx, by, user, "", false)
}

// UpdateUserWithPassword also sets a password, in the same transaction, and ends the
// user's sessions. Their passkeys keep working, unless they're to go as well.
func (s *Service) UpdateUserWithPassword(ctx context.Context, by domain.Actor, user domain.User, password string, removePasskeys bool) (*domain.User, error) {
	if err := s.authorize(ctx, by, ""); err != nil {
		return nil, err
	}
	// It would be a way around the current password.
	if by.Kind == domain.ActorUser && by.ID == user.ID {
		return nil, domain.Invalid("password", "change your own password in your profile")
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return nil, err
	}
	return s.updateUser(ctx, by, user, hash, removePasskeys)
}

func (s *Service) updateUser(ctx context.Context, by domain.Actor, user domain.User, passwordHash string, removePasskeys bool) (*domain.User, error) {
	var out *domain.User
	err := s.store.AuthTx(ctx, func(ctx context.Context) error {
		old, err := s.store.User(ctx, user.ID)
		if err != nil {
			return err
		}
		if !user.UpdatedAt.Equal(old.UpdatedAt) {
			return domain.Conflict("The account has changed. Reload it before saving.")
		}
		u := old
		u.Name, u.Email, u.Role, u.Disabled = user.Name, user.Email, user.Role, user.Disabled
		u.Timezone, u.Hours = user.Timezone, user.Hours
		if old.Role != u.Role {
			u.RoleFromSSO = false // set here now, so signing in no longer changes it
		}
		privileged := old.Role != u.Role || old.Email != u.Email || old.Disabled != u.Disabled
		fields := old.ManagedFields
		if old.Managed && (privileged || !user.Managed || fields.Name && old.Name != u.Name ||
			fields.Timezone && old.Timezone != u.Timezone || fields.Hours && !reflect.DeepEqual(old.Hours, u.Hours)) {
			return domain.ErrManaged
		}
		if passwordHash != "" {
			u.PasswordHash, privileged = passwordHash, true
		}
		self := old.ID
		if privileged {
			self = ""
		}
		if err := s.authorize(ctx, by, self); err != nil {
			return err
		}
		if privileged {
			if err := s.fresh(ctx); err != nil {
				return err
			}
		}
		if err := validateUser(&u); err != nil {
			return err
		}
		if err := s.keepAdmin(ctx, old, u); err != nil {
			return err
		}
		if err := s.saveUser(ctx, by, "user.update", &u); err != nil {
			return err
		}
		if passwordHash != "" {
			if err := s.store.AppendAudit(ctx, by, "user.password.reset", "user", u.ID, u.Name, nil); err != nil {
				return err
			}
			if removePasskeys {
				if _, err := s.deletePasskeys(ctx, by, u, ""); err != nil {
					return err
				}
			}
		}
		if u.Disabled || passwordHash != "" {
			if err := s.store.DeleteOtherSessions(ctx, u.ID, ""); err != nil {
				return err
			}
		}
		out = publicUser(u)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteUser needs the lock for edits, which the caller holds to release the person's incidents.
func (s *Service) DeleteUser(ctx context.Context, by domain.Actor, userID string) error {
	return s.adminTx(ctx, by, func(ctx context.Context) error {
		u, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		if u.Managed {
			return domain.ErrManaged
		}
		if err := s.keepAdmin(ctx, u, domain.User{}); err != nil {
			return err
		}
		if err := s.store.CheckUserRemoval(ctx, u); err != nil {
			return err
		}
		if err := s.store.DeleteUser(ctx, userID); err != nil {
			return err
		}
		return s.store.AppendAudit(ctx, by, "user.delete", "user", userID, u.Name, nil)
	})
}

func (s *Service) UnlinkSSO(ctx context.Context, by domain.Actor, userID string) (*domain.User, error) {
	var u domain.User
	err := s.adminTx(ctx, by, func(ctx context.Context) error {
		if err := s.fresh(ctx); err != nil {
			return err
		}
		old, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		if old.Managed {
			return domain.ErrManaged
		}
		u = old
		u.OIDCSubject, u.RoleFromSSO = nil, false
		if err := s.keepAdmin(ctx, old, u); err != nil {
			return err
		}
		if err := s.saveUser(ctx, by, "user.oidc.unlink", &u); err != nil {
			return err
		}
		return s.store.DeleteOtherSessions(ctx, userID, "")
	})
	if err != nil {
		return nil, err
	}
	return publicUser(u), nil
}
