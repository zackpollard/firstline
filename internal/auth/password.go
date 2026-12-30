package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/zackpollard/firstline/internal/domain"
)

// Bound Argon2's working memory across all requests in this process.
var hashSlots = make(chan struct{}, 3)

const (
	memoryKiB = 64 * 1024
	passes    = 3
	lanes     = 4
)

var hashPrefix = fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$", argon2.Version, memoryKiB, passes, lanes)

func derive(ctx context.Context, password string, salt []byte) ([]byte, error) {
	select {
	case hashSlots <- struct{}{}:
		defer func() { <-hashSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return argon2.IDKey([]byte(password), salt, passes, memoryKiB, lanes, 32), nil
}

func hashPassword(ctx context.Context, password string) (string, error) {
	if n := utf8.RuneCountInString(password); n < 12 || n > 256 || !utf8.ValidString(password) {
		return "", domain.Invalid("password", "use between 12 and 256 characters")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := derive(ctx, password, salt)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return hashPrefix + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key), nil
}

func checkPassword(ctx context.Context, hash, password string) (bool, error) {
	// Only accept the parameter set we issue. Missing and malformed hashes
	// still take a full derivation, with no allocation controlled by the row.
	body, known := strings.CutPrefix(hash, hashPrefix)
	rawSalt, rawKey, ok := strings.Cut(body, "$")
	salt, saltErr := base64.RawStdEncoding.Strict().DecodeString(rawSalt)
	key, keyErr := base64.RawStdEncoding.Strict().DecodeString(rawKey)
	valid := known && ok && saltErr == nil && keyErr == nil && len(salt) == 16 && len(key) == 32
	if !valid {
		salt, key = make([]byte, 16), make([]byte, 32)
	}
	got, err := derive(ctx, password, salt)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, key) == 1 && valid, nil
}

// ownPassword checks the current password of somebody who's signed in. Guesses get as slow as at the
// login: whoever has a stolen session could otherwise find it out here. They only slow down that session,
// so its owner can still change the password in theirs.
func (s *Service) ownPassword(ctx context.Context, u domain.User, session, current string) error {
	key := []string{"own:" + u.ID + "/" + session}
	if err := s.limit.begin(ctx, key, s.deps.Clock); err != nil {
		return tooMany("current", err)
	}
	result := unchecked
	defer func() { s.limit.finish(key, "", s.deps.Clock.Now(), result) }()
	ok, err := checkPassword(ctx, u.PasswordHash, current)
	if err != nil {
		return err
	}
	if !ok {
		result = wrong
		return domain.Invalid("current", "the current password is incorrect")
	}
	result = right
	return nil
}

func (s *Service) SetPassword(ctx context.Context, userID, current, next string) error {
	if !isPerson(ctx, userID) {
		return domain.ErrForbidden
	}
	u, err := s.store.User(ctx, userID)
	if err != nil {
		return err
	}
	if u.Disabled {
		return domain.ErrForbidden
	}
	var keep string
	if p := From(ctx); p != nil {
		keep = p.SessionID
	}
	if u.HasPassword {
		if err := s.ownPassword(ctx, u, keep, current); err != nil {
			return err
		}
	} else if keep == "" {
		return domain.ErrForbidden
	} else if err := s.fresh(ctx); err != nil {
		return err
	}
	hash, err := hashPassword(ctx, next)
	if err != nil {
		return err
	}
	return s.store.AuthTx(ctx, func(ctx context.Context) error {
		fresh, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		if fresh.Disabled || fresh.PasswordHash != u.PasswordHash {
			return domain.Conflict("The account or password has changed. Sign in again.")
		}
		if keep != "" {
			if err := s.store.CheckSession(ctx, userID, keep, s.deps.Clock.Now()); err != nil {
				return err
			}
		}
		fresh.PasswordHash = hash
		if err := s.saveUser(ctx, domain.UserActor(userID), "user.password", &fresh); err != nil {
			return err
		}
		return s.store.DeleteOtherSessions(ctx, userID, keep)
	})
}

func (s *Service) ResetPassword(ctx context.Context, by domain.Actor, userID, next string) error {
	if err := s.authorize(ctx, by, ""); err != nil {
		return err
	}
	hash, err := hashPassword(ctx, next)
	if err != nil {
		return err
	}
	return s.adminTx(ctx, by, func(ctx context.Context) error {
		u, err := s.store.User(ctx, userID)
		if err != nil {
			return err
		}
		u.PasswordHash = hash
		if err := s.saveUser(ctx, by, "user.password.reset", &u); err != nil {
			return err
		}
		return s.store.DeleteOtherSessions(ctx, userID, "")
	})
}
