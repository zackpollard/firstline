package app

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/domain"
)

// It's the way back in for the last admin, so nobody is signed in to allow it.
func TestResetPasswordCommand(t *testing.T) {
	cfg, log := settings(t, nil), slog.New(slog.DiscardHandler)
	c, err := Open(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	u := domain.User{Email: "ada@example.com", Name: "Ada", Role: domain.RoleAdmin, PasswordHash: "lost"}
	if err := c.Store.PutUser(t.Context(), &u); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ResetPasswordCommand(t.Context(), cfg, log, []string{"ada@example.com"}, strings.NewReader("correct horse battery\n"), io.Discard); err != nil {
		t.Fatal(err)
	}
	c, err = Open(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Store.Close() }()
	if _, _, err := auth.New(auth.Deps{Store: c.Store, Config: cfg, Secrets: c.Vault, Clock: c.Clock, Log: log}).Login(t.Context(), u.Email, "correct horse battery", "", ""); err != nil {
		t.Fatal(err)
	}
}
