package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/zackpollard/firstline/internal/configfile"
	"github.com/zackpollard/firstline/internal/plugin/author"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
)

const pluginUsage = `For people who write plugins.

Usage: firstline plugin <command>

  new [what] <name>   start a plugin in a folder of that name. What's in it is one of
                        content        requests, runbooks and the like, which people pick from. Needs no code
                        secret-store   code that reads secrets from where people keep them
  test [folder]       check it, and run it on the answers in tests/. Nothing is sent
  try <call> [input]  let its code ask the real service once, as in try lockers.fetch 12
                        --in folder          where the plugin is
                        --set name=value     what somebody would enter. You're asked for a login
                        --file name=path     one line from a file, which can be a login
                        --show               show secrets, including logins, and successful answers
                        Answer bodies are cut at 4,000 bytes, even with --show.
  show [folder]       what somebody sees when they install it. Also takes a packed file or its address
                        --against old.json   what's new since that one
                        --content            what it offers, written for the config files
  pack [folder]       test it, and write the file to share

Without a folder it's the one you're in. docs/plugins.md goes through all of it, and docs/plugins-code.md
is about code.
`

// pluginCommand needs no server and no settings, so an author can run it anywhere.
func pluginCommand(ctx context.Context, args []string, out io.Writer) error {
	command := "help"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("plugin "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var against string
	var asFiles bool
	once := tryOptions{in: ".", set: map[string]string{}, files: map[string]string{}}
	most := 1
	switch command {
	case "show":
		flags.StringVar(&against, "against", "", "")
		flags.BoolVar(&asFiles, "content", false, "")
	case "try":
		flags.StringVar(&once.in, "in", ".", "")
		flags.Func("set", "", into(once.set))
		flags.Func("file", "", into(once.files))
		flags.BoolVar(&once.show, "show", false, "")
		most = 2
	case "new":
		most = 2
	}
	names, err := anywhere(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		command = "help"
	} else if err != nil {
		return fmt.Errorf("%w\n\n%s", err, pluginUsage)
	}
	if len(names) > most {
		return fmt.Errorf("that's more than plugin %s takes\n\n%s", command, pluginUsage)
	}
	path := "."
	if len(names) == 1 {
		path = names[0]
	}
	switch command {
	case "new":
		return started(names, out)
	case "test":
		_, err := tested(ctx, path, out)
		return err
	case "try":
		return try(ctx, names, once, out)
	case "show":
		return show(ctx, path, against, asFiles, out)
	case "pack":
		return pack(ctx, path, out)
	case "help", "--help", "-h":
		_, err := fmt.Fprint(out, pluginUsage)
		return err
	}
	return fmt.Errorf("unknown command plugin %q\n\n%s", command, pluginUsage)
}

func started(names []string, out io.Writer) error {
	what := author.WithContent
	if len(names) == 2 {
		what, names = names[0], names[1:]
	}
	if len(names) == 0 || what != author.WithContent && what != author.WithSecretStore {
		return fmt.Errorf("say what to start and give it a name, such as firstline plugin new %s my-app", author.WithSecretStore)
	}
	files, err := author.New(".", names[0], what)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n\nIt works already. Try it with firstline plugin test %s\n", strings.Join(files, "\n"), names[0])
	return err
}

// anywhere lets the options stand after a name as well.
func anywhere(flags *flag.FlagSet, args []string) (names []string, err error) {
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return names, nil
		}
		names, args = append(names, flags.Arg(0)), flags.Args()[1:]
	}
}

// into takes name=value.
func into(all map[string]string) func(string) error {
	return func(s string) error {
		name, value, ok := strings.Cut(s, "=")
		if !ok || name == "" {
			return errors.New("write it as name=value")
		}
		all[name] = value
		return nil
	}
}

type tryOptions struct {
	in         string
	set, files map[string]string
	show       bool
}

func try(ctx context.Context, names []string, o tryOptions, out io.Writer) error {
	if len(names) == 0 {
		return errors.New("say what to call, such as firstline plugin try lockers.check")
	}
	p, err := opened(o.in)
	if err != nil {
		return err
	}
	for name, path := range o.files {
		raw, err := os.ReadFile(path) //nolint:gosec // whoever runs this names a file of their own
		if err != nil {
			return fmt.Errorf("--file %s: %w", name, err)
		}
		o.set[name] = strings.TrimRight(string(raw), "\r\n")
	}
	once := author.Once{Call: names[0], Settings: o.set, FromFile: slices.Collect(maps.Keys(o.files)), Ask: asking(ctx, os.Stdin, out), Show: o.show}
	if len(names) == 2 {
		once.Input = &names[1]
	}
	return p.Try(ctx, once, out)
}

// asking gets a login without showing it. If it isn't a person who answers, each one is a line of what comes in.
func asking(ctx context.Context, in *os.File, out io.Writer) func(string, bool) (string, error) {
	lines, fd := bufio.NewReader(in), int(in.Fd()) //nolint:gosec // a file's number is a small one
	return func(label string, required bool) (string, error) {
		if !term.IsTerminal(fd) {
			line, err := lines.ReadString('\n')
			if errors.Is(err, io.EOF) {
				err = nil
			}
			if err == nil && line == "" && required {
				err = fmt.Errorf("%s is needed. Run this in a terminal, which docker run gives it with -it, or pass it in", label)
			}
			return strings.TrimRight(line, "\r\n"), err
		}
		more := ""
		if !required {
			more = " (can be empty)"
		}
		if _, err := fmt.Fprintf(out, "%s%s: ", label, more); err != nil {
			return "", err
		}
		// Ctrl-C has to work here too, and leave a terminal that shows what's typed.
		before, err := term.GetState(fd)
		if err != nil {
			return "", err
		}
		var value []byte
		done := make(chan struct{})
		go func() {
			value, err = term.ReadPassword(fd)
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
			_ = term.Restore(fd, before)
			return "", ctx.Err()
		}
		_, _ = fmt.Fprintln(out)
		return strings.TrimSpace(string(value)), err
	}
}

// opened says what's wrong the way a compiler does, one thing on each line.
func opened(path string) (*author.Plugin, error) {
	p, err := author.Open(path)
	if problems, ok := errors.AsType[file.Problems](err); ok {
		return nil, fmt.Errorf("this can't be installed yet\n%w", problems)
	}
	return p, err
}

func tested(ctx context.Context, path string, out io.Writer) (*author.Plugin, error) {
	p, err := opened(path)
	if err != nil {
		return nil, err
	}
	lines, ok := p.Test(ctx)
	for _, line := range lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("not every test passed")
	}
	_, err = fmt.Fprintf(out, "%s %s can be installed.\n", p.Name, p.Version)
	return p, err
}

func show(ctx context.Context, path, against string, asFiles bool, out io.Writer) error {
	p, err := from(ctx, path)
	if err != nil {
		return err
	}
	if asFiles {
		text, err := configfile.PluginContent(p.Content)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, text)
		return err
	}
	var before *author.Plugin
	if against != "" {
		if before, err = from(ctx, against); err != nil {
			return fmt.Errorf("the earlier one: %w", err)
		}
	}
	_, err = io.WriteString(out, p.Show(before))
	return err
}

// from also takes the address of a packed file, for somebody who wants to pin it.
func from(ctx context.Context, path string) (*author.Plugin, error) {
	if !strings.Contains(path, "://") {
		return opened(path)
	}
	raw, _, err := plugins.Fetch(ctx, path)
	if err != nil {
		return nil, err
	}
	return author.Read(raw)
}

func pack(ctx context.Context, path string, out io.Writer) error {
	if info, err := os.Stat(path); err == nil && !info.IsDir() { //nolint:gosec // it's the author's own folder
		return errors.New("that's a packed file already")
	}
	p, err := tested(ctx, path, out)
	if err != nil {
		return err
	}
	name := p.Packed()
	if old, err := os.ReadFile(name); err == nil && !bytes.Equal(old, p.Raw) { //nolint:gosec // an ID and a version, both checked
		if _, err := fmt.Fprintf(out, "\nThere was another %s here, which is replaced now. If anybody has that one, give this one a new version.\n", name); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.WriteFile(name, p.Raw, 0o644); err != nil { //nolint:gosec // it's meant to be shared
		return fmt.Errorf("the file can't be written here: %w", err)
	}
	_, err = fmt.Fprintf(out, "\n%s\nsha256  %s\n", name, file.Digest(p.Raw))
	return err
}
