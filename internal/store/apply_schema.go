package store

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// CheckSchema compares the database with the embedded migrations without even
// creating the version table. A preview must leave the running server usable.
func (s *Store) CheckSchema(ctx context.Context) error {
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return err
	}
	var latest int
	for _, name := range names {
		prefix, _, _ := strings.Cut(path.Base(name), "_")
		version, err := strconv.Atoi(prefix)
		if err != nil {
			return fmt.Errorf("migration %s has no number: %w", name, err)
		}
		latest = max(latest, version)
	}
	exists := "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type='table' AND name='schema_migrations')"
	if s.Replicated() {
		exists = "SELECT to_regclass('schema_migrations') IS NOT NULL"
	}
	initialized, err := one(ctx, s, scanBool, exists)
	if err != nil {
		return err
	}
	var current int
	if initialized {
		if err := s.q(ctx).QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&current); err != nil {
			return err
		}
	}
	switch {
	case current < latest:
		return fmt.Errorf("the database schema (%d) is behind this version of Firstline (%d). A dry run cannot upgrade it", current, latest)
	case current > latest:
		return fmt.Errorf("the database schema (%d) is ahead of this version of Firstline (%d). Run a newer Firstline", current, latest)
	default:
		return nil
	}
}
