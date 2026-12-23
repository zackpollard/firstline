package store

import (
	"context"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// steps are the parts of migrations that SQL can't do on both databases. Each runs after its
// file, in the same transaction. The tables are as they were then, so a step has its own queries.
var steps = map[int]func(*Store, context.Context) error{9: (*Store).hideJobIDs}

// wrote is where a check's name or message can be, besides its alerts. The conversations of runs
// in progress stay as they are: the API refuses the model's own thinking once a word has changed.
// They're deleted when their run ends.
var wrote = []texts{
	{"incidents", "id", "", []string{"title", "public_title", "summary", "postmortem"}},
	{"timeline", "id", "", []string{"title", "body", "data"}},
	{"updates", "id", "", []string{"body"}},
	{"pages", "id", "", []string{"title", "body", "reasons"}},
	{"questions", "id", "", []string{"body", "options", "answer"}},
	// The others can still run, with what was approved.
	{"tool_calls", "id", " AND status NOT IN ('pending_approval', 'approved', 'running')", []string{"args", "reason", "output"}},
	{"responder_messages", "id", "", []string{"body"}},
	{"memories", "id", "", []string{"title", "body"}},
	{"experience", "component_id || '/' || version", "", []string{"document"}},
	{"lessons", "incident_id || '/' || opening", "", []string{"result"}},
	{"changes", "id", "", []string{"title", "body"}},
	{"notifications", "id", "", []string{"payload"}},
	{"audit", "id", "", []string{"object_name", "data"}},
}

type texts struct {
	table, key, only string
	columns          []string
}

// hideJobIDs has the checks from Healthchecks go by the hash of their job's ID, like sources.ByHash.
// The ID opens the job's address, and everyone who can sign in could read it.
func (s *Store) hideJobIDs(ctx context.Context) error {
	jobs, err := all(ctx, s, func(r scanner) (c domain.Check, err error) {
		err = r.Scan(&c.ID, &c.SourceID, &c.ExternalKey, &c.Name, jsonCol{&c.Labels})
		return c, err
	}, `SELECT c.id, c.source_id, c.external_key, c.name, c.labels FROM checks c JOIN sources s ON s.id = c.source_id WHERE s.kind = 'healthchecks'`)
	if err != nil {
		return err
	}
	jobs = slices.DeleteFunc(jobs, func(c domain.Check) bool { return !domain.IsUUID(c.ExternalKey) })
	if len(jobs) == 0 {
		return nil
	}
	var names, inText, unique []string // each ID, and what takes its place
	for _, c := range jobs {
		hash := id.Hash(c.ExternalKey)
		names = append(names, c.ExternalKey, domain.UnnamedJob(hash))
		unique = append(unique, c.ExternalKey, hash)
		if c.Name == c.ExternalKey {
			inText = append(inText, c.ExternalKey, domain.UnnamedJob(hash))
		} else {
			inText = append(inText, c.ExternalKey, "[redacted]")
		}
	}
	rename := strings.NewReplacer(names...)

	rules, err := all(ctx, s, func(r scanner) (v domain.CheckRule, err error) {
		err = r.Scan(&v.SourceID, &v.MatchName, jsonCol{&v.MatchLabels}, &v.Managed)
		return v, err
	}, `SELECT source_id, match_name, match_labels, managed FROM check_rules ORDER BY position, id`)
	if err != nil {
		return err
	}
	later := slices.Clone(rules)
	for i, r := range later {
		if !r.Managed { // the files still say what they say
			later[i].MatchName = rename.Replace(r.MatchName)
		}
	}
	for _, c := range jobs {
		code, was := c.ExternalKey, ruleOf(rules, c)
		if c.Name == code {
			c.Name = domain.UnnamedJob(id.Hash(code))
		}
		if _, err := s.exec(ctx, `UPDATE alerts SET title = CASE WHEN title = ? THEN ? ELSE title END, payload = REPLACE(payload, ?, '[redacted]') WHERE check_id = ?`,
			code, c.Name, code, c.ID); err != nil {
			return err
		}
		// When another rule would take it now, or none, what the first one decided stays.
		if _, err := s.exec(ctx, `UPDATE checks SET external_key = ?, name = ?, configured = configured OR ? WHERE id = ?`,
			id.Hash(code), c.Name, was != ruleOf(later, c), c.ID); err != nil {
			return err
		}
	}

	for _, in := range []texts{{"check_rules", "id", "", []string{"match_name"}}, {"runbooks", "id", "", []string{"checks"}}} {
		if err := s.replaceIDs(ctx, in, rename); err != nil {
			return err
		}
	}
	// No two memories can have the same title.
	if err := s.replaceIDs(ctx, texts{"memories", "id", "", []string{"title_key"}}, strings.NewReplacer(unique...)); err != nil {
		return err
	}
	for _, in := range wrote {
		if err := s.replaceIDs(ctx, in, strings.NewReplacer(inText...)); err != nil {
			return err
		}
	}
	return nil
}

func ruleOf(rules []domain.CheckRule, c domain.Check) int {
	return slices.IndexFunc(rules, func(r domain.CheckRule) bool { return r.Matches(c) })
}

// replaceIDs goes row by row, because there can be thousands of IDs.
func (s *Store) replaceIDs(ctx context.Context, in texts, ids *strings.Replacer) error {
	like, set := make([]string, len(in.columns)), make([]string, len(in.columns))
	for i, c := range in.columns {
		like[i], set[i] = c+` LIKE '%________-____-____-____-____________%'`, c+` = ?`
	}
	rows, err := all(ctx, s, scanString, `SELECT `+in.key+` FROM `+in.table+` WHERE (`+strings.Join(like, ` OR `)+`)`+in.only)
	if err != nil {
		return err
	}
	for _, row := range rows {
		was, err := one(ctx, s, func(r scanner) ([]string, error) {
			values, into := make([]string, len(in.columns)), make([]any, len(in.columns))
			for i := range values {
				into[i] = &values[i]
			}
			return values, r.Scan(into...)
		}, `SELECT `+strings.Join(in.columns, `, `)+` FROM `+in.table+` WHERE `+in.key+` = ?`, row)
		if err != nil {
			return err
		}
		args, changed := []any{}, false
		for _, text := range was {
			args = append(args, ids.Replace(text))
			changed = changed || args[len(args)-1] != text
		}
		if !changed {
			continue
		}
		if err := s.execOne(ctx, `UPDATE `+in.table+` SET `+strings.Join(set, `, `)+` WHERE `+in.key+` = ?`, append(args, row)...); err != nil {
			return err
		}
	}
	return nil
}
