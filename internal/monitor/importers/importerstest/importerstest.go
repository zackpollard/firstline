// Package importerstest is the contract that every kind of importer has to keep.
package importerstest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

// strangers are files that none of them can read.
var strangers = map[string]string{
	"an empty file":        "",
	"a picture":            "\x89PNG\r\n\x1a\n" + integrationtest.Secret,
	"half a database":      "SQLite format 3\x00" + strings.Repeat(integrationtest.Secret, 100),
	"a very long line":     strings.Repeat("x", 1<<20) + integrationtest.Secret,
	"something else again": `{"checks":"` + integrationtest.Secret + `"}`,
}

// Problems says how an importer breaks the contract. It's empty for a good one. dir is empty.
func Problems(d importers.Definition, dir string) []string {
	var out integrationtest.Findings
	for _, f := range d.Fields {
		if f.Type == "secret" && !f.Secret {
			out.Add("%s isn't marked as a secret, so it could turn up in an error", f.Name)
		}
		if f.Secret && !strings.Contains(d.Example[f.Name], integrationtest.Secret) {
			out.Add("the example has no %s in %s", integrationtest.Secret, f.Name)
		}
	}
	settings := d.Complete(d.Example)
	if field, why := d.Check(settings); why != "" {
		out.Add("it refuses its own example: %s: %s", field, why)
		return out
	}
	try := func(what string, s *integrationtest.Server, file string) {
		var err error
		var list []importers.Proposal
		said := integrationtest.Logged(func(log *slog.Logger) {
			list, err = d.Read(context.Background(), importers.Request{Runtime: s.Runtime(log), Settings: settings, File: file})
		})
		var invalid *domain.InvalidError
		switch {
		case err == nil:
			out.Add("it takes %s for success, with %d monitors", what, len(list))
			return
		case !errors.As(err, &invalid):
			out.Add("what it says about %s isn't from integration.Invalid", what)
		case invalid.Field != importers.File && !slices.ContainsFunc(d.Fields, func(f integration.Field) bool { return f.Name == invalid.Field }):
			out.Add("what it says about %s is about %s, which it doesn't ask for", what, invalid.Field)
		}
		if integrationtest.Holds(err.Error()) {
			out.Add("it has a credential, an answer or a part of the file in its error")
		}
		if integrationtest.Holds(said) {
			out.Add("it logs a credential, an answer or a part of the file")
		}
	}
	if d.Has(importers.File) {
		for what, text := range strangers {
			path := filepath.Join(dir, "upload")
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				out.Add("%v", err)
				return out
			}
			s := &integrationtest.Server{Status: 200}
			try(what, s, path)
			if len(s.Sent()) > 0 {
				out.Add("it asks somebody about the file")
			}
			if left, err := os.ReadDir(dir); err != nil || len(left) != 1 {
				out.Add("it leaves something beside the file")
			}
		}
		return out
	}
	for _, status := range []int{0, 200, 302, 401, 403, 429, 503} {
		s := &integrationtest.Server{Status: status}
		try(fmt.Sprintf("status %d", status), s, "")
		for _, sent := range s.Sent() {
			for _, f := range d.Fields {
				if f.Type != "url" && strings.Contains(d.Example[f.Name], sent.Host) {
					out.Add("%s says where the login goes, so its type has to be url", f.Name)
				}
			}
		}
	}
	if !integrationtest.Notices(func(ctx context.Context, s *integrationtest.Server) {
		if _, err := d.Read(ctx, importers.Request{Runtime: s.Runtime(nil), Settings: settings}); err == nil {
			out.Add("it takes no answer for success")
		}
	}) {
		out.Add("it goes on after its time is up")
	}
	return out
}
