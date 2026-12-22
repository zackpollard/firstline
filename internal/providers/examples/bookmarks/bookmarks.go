// Package bookmarks is an example of an importer. It reads a text file with a web address in
// each line, and after it the name that the monitor gets.
package bookmarks

import (
	"bufio"
	"context"
	"os"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

var errOther = integration.Invalid(importers.File, "This isn't a list of web addresses.")

func read(_ context.Context, r importers.Request) ([]importers.Proposal, error) {
	f, err := os.Open(r.File)
	if err != nil {
		return nil, errOther
	}
	defer f.Close()
	var found []importers.Proposal
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		address, name, _ := strings.Cut(strings.TrimSpace(lines.Text()), " ")
		if address == "" {
			continue
		}
		if !integration.Endpoint(address) {
			return nil, errOther
		}
		p := importers.Proposal{Key: address, Monitor: importers.Monitor{
			Kind: importers.HTTP, Name: name, IntervalSeconds: 60, Enabled: true, Config: importers.Config{URL: address},
		}}
		if name == "" {
			p.Monitor.Name = address
			p.Changed = []string{"It has no name in the file, so it's called after its address."}
		}
		found = append(found, p)
	}
	if lines.Err() != nil || len(found) == 0 {
		return nil, errOther
	}
	return found, nil
}

func Definition() importers.Definition {
	return importers.Definition{
		Info: integration.Info{
			Kind: "bookmarks", Name: "Bookmarks", Description: "A list of web addresses.", Docs: "docs/integrations.md#importers",
			Capabilities: []integration.Capability{{Name: importers.File}},
		},
		Read: read,
	}
}
