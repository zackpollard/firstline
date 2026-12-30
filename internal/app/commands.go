package app

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/status"
)

// newStore is a line of a plan about a secret store whose login could be another one now.
var newStore = regexp.MustCompile(`^(Create|Adopt|Update) store `)

// ApplyCommand applies config files without a running server.
func ApplyCommand(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("apply", flag.ContinueOnError)
	flags.SetOutput(out)
	dryRun := flags.Bool("dry-run", false, "show what would change without changing it or trying a secret store's login")
	dir := flags.String("dir", cfg.ConfigDir, "directory of config files (default $FIRSTLINE_CONFIG_DIR)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *dir == "" {
		return errors.New("say where the files are with --dir or FIRSTLINE_CONFIG_DIR")
	}
	c, err := openCore(ctx, cfg, log, *dryRun)
	if err != nil {
		return err
	}
	defer func() { _ = c.Store.Close() }()
	projector := status.New(status.Deps{Store: c.Store, Publisher: c.Bus, Settings: c.Vault, Clock: c.Clock, Log: log})
	signals := ingest.New(ingest.Deps{Store: c.Store, Publisher: c.Bus, Projector: projector, Settings: c.Vault, Clock: c.Clock, Log: log, PublicURL: cfg.PublicURL})
	if !*dryRun {
		if err := signals.EnsureBuiltin(ctx); err != nil {
			return err
		}
	}
	incidents := incident.New(incident.Deps{Store: c.Store, Publisher: c.Bus, Projector: projector, Settings: c.Vault, Clock: c.Clock, Log: log})
	installed := &plugins.Service{Store: c.Store, Box: c.Box, Vault: c.Vault, Publisher: c.Bus, Clock: c.Clock, Code: plugins.NewCode("", log), Requests: requests.Service{DB: c.Store, Box: c.Box, Secrets: c.Vault, Clock: c.Clock, Log: log}}
	defer installed.Code.Close()
	plan, err := configFiles(c, projector, signals, incidents, installed).Apply(ctx, *dir, *dryRun)
	if err != nil {
		return err
	}
	lines := plan.Lines()
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	if len(lines) == 0 {
		_, err = fmt.Fprintln(out, "Nothing to change.")
	}
	if err == nil && *dryRun && slices.ContainsFunc(lines, newStore.MatchString) {
		_, err = fmt.Fprintln(out, "A preview doesn't try the login of a secret store. Once the files are applied, press Test login under Settings, Secrets.")
	}
	return err
}

// ResetPasswordCommand sets a password for someone who's locked out. The new
// password is read from standard input.
func ResetPasswordCommand(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: firstline reset-password <email>  (the new password is read from standard input)")
	}
	c, err := Open(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer func() { _ = c.Store.Close() }()
	user, err := c.Store.UserByEmail(ctx, args[0])
	if err != nil {
		return fmt.Errorf("no account for %s: %w", args[0], err)
	}
	if _, err := fmt.Fprint(out, "New password: "); err != nil {
		return err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	accounts := auth.New(auth.Deps{Store: c.Store, Config: cfg, Secrets: c.Vault, Clock: c.Clock, Log: log})
	if err := accounts.ResetPassword(ctx, commandLine, user.ID, strings.TrimRight(line, "\r\n")); err != nil {
		return err
	}
	if _, err = fmt.Fprintf(out, "\nPassword changed for %s. They've been signed out everywhere.\n", user.Email); err != nil {
		return err
	}
	passkeys, err := accounts.CountPasskeys(ctx)
	if n := passkeys[user.ID]; err == nil && n > 0 {
		_, err = fmt.Fprintf(out, "They have %s, which can still sign them in. To remove what's lost, run: firstline remove-passkeys %s\n", passkeyCount(n), user.Email)
	}
	return err
}

func passkeyCount(n int) string {
	if n == 1 {
		return "a passkey"
	}
	return fmt.Sprintf("%d passkeys", n)
}

// RemovePasskeysCommand is for someone who lost their passkeys, and has no admin to ask.
func RemovePasskeysCommand(ctx context.Context, cfg *config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: firstline remove-passkeys <email>")
	}
	c, err := Open(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer func() { _ = c.Store.Close() }()
	user, err := c.Store.UserByEmail(ctx, args[0])
	if err != nil {
		return fmt.Errorf("no account for %s: %w", args[0], err)
	}
	signed, err := c.Store.SignsApprovals(ctx, user.ID)
	if err != nil {
		return err
	}
	n, err := auth.New(auth.Deps{Store: c.Store, Config: cfg, Secrets: c.Vault, Clock: c.Clock, Log: log}).RemovePasskeys(ctx, commandLine, user.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = fmt.Fprintf(out, "%s has no passkeys, so nothing changed.\n", user.Email)
		return err
	}
	left := "They can still sign in with their password."
	switch {
	case user.Disabled:
		left = "Their account is disabled."
	// A link to a provider that Firstline had before signs nobody in.
	case !user.HasPassword && cfg.OIDC.Enabled() && user.OIDCSubject != nil && strings.HasPrefix(*user.OIDCSubject, cfg.OIDC.Issuer+"#"):
		left = "They can still sign in with " + cfg.OIDC.Name + "."
	case !user.HasPassword:
		left = "They have no other way to sign in. To give them a password, run: firstline reset-password " + user.Email
	}
	if signed {
		left += "\nThey approve without a passkey now, until they add one and turn that on again."
	}
	_, err = fmt.Fprintf(out, "Removed %s of %s. They've been signed out everywhere.\n%s\n", passkeyCount(n), user.Email, left)
	return err
}
