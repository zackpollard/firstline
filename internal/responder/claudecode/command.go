package claudecode

import (
	"context"
	"errors"
	"os"
	"syscall"

	"github.com/zackpollard/firstline/internal/config"
)

// Main is the `firstline claude ...` command. It becomes the installed Claude Code,
// with the configuration the responder uses and the terminal attached, so an operator
// can sign in. It returns only when that fails.
func Main(_ context.Context, args []string, lookup func(string) (string, bool)) error {
	path, argv, env, err := command(args, lookup)
	if err != nil {
		return err
	}
	return syscall.Exec(path, argv, env) //nolint:gosec // running the operator's Claude Code is the point
}

func command(args []string, lookup func(string) (string, bool)) (path string, argv, env []string, err error) {
	c, err := config.Load(lookup)
	if err != nil {
		return "", nil, nil, err
	}
	p := New(Config{Bin: c.ClaudeBin, DataDir: c.DataDir}).paths()
	path, ok := p.find()
	if !ok {
		return "", nil, nil, errors.New("Claude Code isn't installed yet. Install it from the console, on the responder's page") //nolint:staticcheck // starts with a name
	}
	if len(args) > 0 && args[0] == "login" {
		args = append([]string{"auth"}, args...)
	}
	var terminal []string
	for _, name := range []string{"TERM", "COLORTERM", "COLUMNS", "LINES"} {
		if value := os.Getenv(name); value != "" {
			terminal = append(terminal, name+"="+value)
		}
	}
	return path, append([]string{"claude"}, args...), p.env(terminal...), nil
}
