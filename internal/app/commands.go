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
	plan, err := configFiles(c, projector, signals, incidents).Apply(ctx, *dir, *dryRun)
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
	_, err = fmt.Fprintf(out, "\nPassword changed for %s. They've been signed out everywhere.\n", user.Email)
	return err
}
