package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zackpollard/firstline/internal/configfile"
	"github.com/zackpollard/firstline/internal/plugin/author"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
)

const pluginUsage = `For people who write plugins.

Usage: firstline plugin <command>

  new <name>       start a plugin in a folder of that name
  test [folder]    check it, and try its requests on the answers in tests/
  show [folder]    what somebody sees when they install it. Also takes a packed file or its address
                     --against old.json   what's new since that one
                     --content            what it offers, written for the config files
  pack [folder]    test it, and write the file to share

Without a folder it's the one you're in. docs/plugins.md goes through all of it.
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
	if command == "show" {
		flags.StringVar(&against, "against", "", "")
		flags.BoolVar(&asFiles, "content", false, "")
	}
	names, err := anywhere(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		command = "help"
	} else if err != nil {
		return fmt.Errorf("%w\n\n%s", err, pluginUsage)
	}
	if len(names) > 1 {
		return fmt.Errorf("one name is enough\n\n%s", pluginUsage)
	}
	path := "."
	if len(names) == 1 {
		path = names[0]
	}
	switch command {
	case "new":
		if len(names) == 0 {
			return errors.New("give it a name, such as firstline plugin new my-app")
		}
		files, err := author.New(".", path)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\n\nIt works already. Try it with firstline plugin test %s\n", strings.Join(files, "\n"), path)
		return err
	case "test":
		_, err := tested(path, out)
		return err
	case "show":
		return show(ctx, path, against, asFiles, out)
	case "pack":
		return pack(path, out)
	case "help", "--help", "-h":
		_, err := fmt.Fprint(out, pluginUsage)
		return err
	}
	return fmt.Errorf("unknown command plugin %q\n\n%s", command, pluginUsage)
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

// opened says what's wrong the way a compiler does, one thing on each line.
func opened(path string) (*author.Plugin, error) {
	p, err := author.Open(path)
	if problems, ok := errors.AsType[file.Problems](err); ok {
		return nil, fmt.Errorf("this can't be installed yet\n%w", problems)
	}
	return p, err
}

func tested(path string, out io.Writer) (*author.Plugin, error) {
	p, err := opened(path)
	if err != nil {
		return nil, err
	}
	lines, ok := p.Try()
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return nil, err
		}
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
	f, err := content.Read(raw)
	return &author.Plugin{File: f, Raw: raw}, err
}

func pack(path string, out io.Writer) error {
	if info, err := os.Stat(path); err == nil && !info.IsDir() { //nolint:gosec // it's the author's own folder
		return errors.New("that's a packed file already")
	}
	p, err := tested(path, out)
	if err != nil {
		return err
	}
	name := p.Packed()
	if old, err := os.ReadFile(name); err == nil && !bytes.Equal(old, p.Raw) { //nolint:gosec // an ID and a version, both checked
		if _, err := fmt.Fprintf(out, "\nThere was another %s here, which is replaced now. If anybody has that one, give this one a new version.\n", name); err != nil {
			return err
		}
	}
	if err := os.WriteFile(name, p.Raw, 0o644); err != nil { //nolint:gosec // it's meant to be shared
		return fmt.Errorf("the file can't be written here: %w", err)
	}
	_, err = fmt.Fprintf(out, "\n%s\nsha256  %s\n", name, file.Digest(p.Raw))
	return err
}
