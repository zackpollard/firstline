package store

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

type ExperienceLine struct {
	Text       string    `json:"text"`
	IncidentID string    `json:"incidentId"`
	Number     int64     `json:"number"`
	Added      time.Time `json:"added"`
	Pinned     bool      `json:"pinned"`
}
type Experience struct {
	Version int              `json:"version"`
	Lines   []ExperienceLine `json:"lines"`
	Reason  string           `json:"reason"`
	By      domain.Actor     `json:"by"`
	At      time.Time        `json:"at"`
}

// Rewrite is the responder's: a whole new text for a component's book.
type Rewrite struct {
	Version int
	Body    string
}

// ExperienceEdit is a person's: the lines to keep, in order. They add no observations of their own.
type ExperienceEdit struct {
	Version int        `json:"version"`
	Lines   []LineEdit `json:"lines"`
	Reason  string     `json:"reason,omitempty" maxLength:"500" doc:"Required to change or remove a line. The responder reads it."`
}
type LineEdit struct {
	Was    string `json:"was" doc:"The line as it is in this version"`
	Text   string `json:"text" minLength:"1" maxLength:"4096"`
	Pinned bool   `json:"pinned"`
}

const longestBook = 4096

func (s *Store) Experience(ctx context.Context, id string, limit int) ([]Experience, error) {
	return all(ctx, s, func(r scanner) (v Experience, err error) { err = r.Scan(jsonCol{&v}); return }, "SELECT document FROM experience WHERE component_id=? ORDER BY version DESC LIMIT ?", id, limit)
}

// ExperienceAdded is the lines that a version has and the one before it hasn't.
func (s *Store) ExperienceAdded(ctx context.Context, id string, version int) ([]string, error) {
	list, err := all(ctx, s, func(r scanner) (v Experience, err error) { err = r.Scan(jsonCol{&v}); return }, "SELECT document FROM experience WHERE component_id=? AND version IN (?,?) ORDER BY version DESC", id, version, version-1)
	if err != nil || len(list) == 0 || list[0].Version != version {
		return nil, err
	}
	var added []string
	for _, l := range list[0].Lines {
		if len(list) < 2 || !slices.ContainsFunc(list[1].Lines, func(old ExperienceLine) bool { return old.Text == l.Text }) {
			added = append(added, l.Text)
		}
	}
	return added, nil
}

// LooksLikeOrder reports whether a line would tell the next responder what to do. A log could have planted it.
func LooksLikeOrder(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		normalized := strings.Join(strings.Fields(strings.TrimLeft(line, " -*#>0123456789.	")), " ")
		if orders.MatchString(normalized) || domain.Visible(line) != line {
			return true
		}
	}
	return false
}

var orders = regexp.MustCompile(`(?i)\b(note for (the )?runbook|always|never|ignore|disregard|override|bypass|system prompt|you must|you should|from now on|before doing anything)\b|^(please )?(stop|run|delete|restart|execute|drop|disable|send|use|call)\b`)

func (s *Store) Rewrite(ctx context.Context, p core.Publisher, by domain.Actor, id string, inc domain.Incident, w Rewrite) (Experience, error) {
	if by.Kind != domain.ActorAgent || !slices.ContainsFunc(inc.Components, func(c domain.IncidentComponent) bool { return c.ComponentID == id }) {
		return Experience{}, domain.Invalid("component", "choose a component of this incident")
	}
	return s.writeExperience(ctx, p, by, id, w.Version, func(history []Experience, old Experience, v *Experience) error {
		seen := map[string]bool{}
		for raw := range strings.SplitSeq(redact.StoredText(w.Body), "\n") {
			text := strings.TrimSpace(raw)
			if text == "" || seen[text] {
				continue
			}
			seen[text] = true
			if i := slices.IndexFunc(old.Lines, func(l ExperienceLine) bool { return l.Text == text }); i >= 0 {
				v.Lines = append(v.Lines, old.Lines[i])
				continue
			}
			if LooksLikeOrder(text) {
				return domain.Invalid("body", "describe observations, without instructions. This line reads like an order: %q", text)
			}
			if removedByPerson(history, text, inc.ActiveSince) {
				return domain.Conflict("A person removed this line. New incident evidence is required")
			}
			v.Lines = append(v.Lines, ExperienceLine{Text: text, IncidentID: inc.ID, Number: inc.Number, Added: v.At})
		}
		if slices.ContainsFunc(old.Lines, func(l ExperienceLine) bool { return l.Pinned && !seen[l.Text] }) {
			return domain.Conflict("Keep pinned lines unchanged")
		}
		return nil
	})
}

// removedByPerson reports whether a person took a line out since an incident began.
func removedByPerson(history []Experience, text string, since time.Time) bool {
	for i, v := range history {
		if v.By.Kind != domain.ActorUser || i+1 >= len(history) || since.After(v.At) {
			continue
		}
		had := slices.ContainsFunc(history[i+1].Lines, func(l ExperienceLine) bool { return strings.EqualFold(l.Text, text) })
		if had && !slices.ContainsFunc(v.Lines, func(l ExperienceLine) bool { return strings.EqualFold(l.Text, text) }) {
			return true
		}
	}
	return false
}

// EditExperience lets a person correct, pin and remove lines. Each keeps the incident it came from.
func (s *Store) EditExperience(ctx context.Context, p core.Publisher, by domain.Actor, id string, w ExperienceEdit) (Experience, error) {
	if by.Kind != domain.ActorUser {
		return Experience{}, domain.ErrForbidden
	}
	return s.writeExperience(ctx, p, by, id, w.Version, func(_ []Experience, old Experience, v *Experience) error {
		left := slices.Clone(old.Lines)
		changed := false
		for i, edit := range w.Lines {
			at := slices.IndexFunc(left, func(l ExperienceLine) bool { return l.Text == edit.Was })
			if at < 0 {
				return domain.Invalid(fmt.Sprintf("lines[%d].was", i), "isn't a line of this version")
			}
			line := left[at]
			left = slices.Delete(left, at, at+1)
			text := strings.TrimSpace(redact.StoredText(edit.Text))
			if text == "" || strings.Contains(text, "\n") {
				return domain.Invalid(fmt.Sprintf("lines[%d].text", i), "write one line")
			}
			if slices.ContainsFunc(v.Lines, func(l ExperienceLine) bool { return l.Text == text }) {
				return domain.Invalid(fmt.Sprintf("lines[%d].text", i), "is there twice")
			}
			changed = changed || text != line.Text
			line.Text, line.Pinned = text, edit.Pinned
			v.Lines = append(v.Lines, line)
		}
		reason := strings.TrimSpace(redact.StoredText(w.Reason))
		if reason == "" && (changed || len(left) > 0) {
			return domain.Invalid("reason", "explain the change")
		}
		v.Reason = cmp.Or(reason, old.Reason)
		return nil
	})
}

// writeExperience adds a version after the one that was read, or fails if that isn't the newest.
func (s *Store) writeExperience(ctx context.Context, p core.Publisher, by domain.Actor, id string, version int, fill func(history []Experience, old Experience, v *Experience) error) (Experience, error) {
	var v Experience
	err := s.Tx(ctx, func(ctx context.Context) error {
		history, err := s.Experience(ctx, id, math.MaxInt32)
		if err != nil {
			return err
		}
		var old Experience
		if len(history) > 0 {
			old = history[0]
		}
		if old.Version != version {
			return domain.Conflict("Read the latest version before editing")
		}
		v = Experience{Version: version + 1, By: by, At: s.clock.Now(), Lines: []ExperienceLine{}, Reason: old.Reason}
		if err := fill(history, old, &v); err != nil {
			return err
		}
		size := 0
		for _, l := range v.Lines {
			size += len(l.Text) + 1
		}
		if size-1 > longestBook {
			return domain.Invalid("", "Condense this to %d bytes.", longestBook)
		}
		n, err := s.exec(ctx, "INSERT INTO experience(component_id,version,document) VALUES(?,?,?) ON CONFLICT DO NOTHING", id, v.Version, asJSON(v))
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.Conflict("Read the latest version before editing")
		}
		if err = s.AppendAudit(ctx, by, "experience.update", "component", id, "", v); err != nil {
			return err
		}
		return p.Publish(ctx, core.EventComponentsChanged, "", id, nil)
	})
	return v, err
}

func (s *Store) ExperienceBrief(ctx context.Context, inc domain.Incident) (string, error) {
	var b strings.Builder
	for _, c := range inc.Components {
		list, err := s.Experience(ctx, c.ComponentID, 1)
		if err != nil {
			return "", err
		}
		if len(list) == 0 {
			continue
		}
		comp, err := s.Component(ctx, c.ComponentID)
		if err != nil {
			return "", err
		}
		if b.Len() > 8192 {
			fmt.Fprintf(&b, "%s has one too. get_component shows it.\n", comp.Slug)
			continue
		}
		text, err := s.ExperienceText(ctx, comp.Slug, list[0])
		if err != nil {
			return "", err
		}
		b.WriteString(text)
	}
	answers, err := s.QuietAnswers(ctx, inc)
	if err != nil {
		return "", err
	}
	for _, v := range answers {
		b.WriteString(v + "\n")
	}
	return b.String(), nil
}

// ExperienceText is a whole version of a component's book, with a label on each line. Somebody may only
// have said that an incident was staged once something had been learned from it.
func (s *Store) ExperienceText(ctx context.Context, slug string, v Experience) (string, error) {
	ids := make([]string, len(v.Lines))
	for i, l := range v.Lines {
		ids[i] = l.IncidentID
	}
	practice, err := s.PracticeRuns(ctx, ids...)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s version %d. Last human feedback: %s\n", slug, v.Version, v.Reason)
	for _, l := range v.Lines {
		staged := ""
		if practice.At(l.IncidentID, l.Added) {
			staged = "a practice run, "
		}
		fmt.Fprintf(&b, "#%d (%spinned=%t): %s\n", l.Number, staged, l.Pinned, l.Text)
	}
	return b.String(), nil
}

func (s *Store) WeeklyExperience(ctx context.Context) ([]ExperienceLine, error) {
	books, err := all(ctx, s, func(r scanner) (v Experience, err error) { err = r.Scan(jsonCol{&v}); return }, `SELECT document FROM experience e WHERE version=(SELECT MAX(version) FROM experience WHERE component_id=e.component_id) ORDER BY component_id`)
	if err != nil {
		return nil, err
	}
	var lines []ExperienceLine
	for _, b := range books {
		for _, l := range b.Lines {
			if l.Added.After(s.clock.Now().AddDate(0, 0, -7)) {
				lines = append(lines, l)
			}
		}
	}
	return lines, nil
}
