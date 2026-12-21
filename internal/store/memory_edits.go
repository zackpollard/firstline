package store

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
)

type MemoryWrite struct {
	Action      string
	ThroughTool bool
	ID          string
	IncidentID  *string
	Edit        domain.MemoryEdit
}

// WriteMemory serializes admission, edits and any retirements they cause.
func (s *Store) WriteMemory(ctx context.Context, p core.Publisher, by domain.Actor, w MemoryWrite) (domain.Memory, error) {
	var result domain.Memory
	err := s.RetryTx(ctx, func(ctx context.Context) error {
		if s.Replicated() {
			if _, err := s.q(ctx).ExecContext(ctx, "SELECT pg_advisory_xact_lock(4602546)"); err != nil {
				return err
			}
		}
		var err error
		result, err = s.writeMemory(ctx, p, by, w)
		return err
	})
	return result, err
}

func (s *Store) writeMemory(ctx context.Context, p core.Publisher, by domain.Actor, w MemoryWrite) (domain.Memory, error) {
	var old domain.Memory
	var links []domain.MemoryLink
	create := w.Action == "create"
	if create {
		if by.Kind == domain.ActorAgent {
			n, err := one(ctx, s, scanInt64, `SELECT count(*) FROM audit WHERE actor_id=? AND actor_kind='agent' AND action='memory.create'`, by.ID)
			if err != nil {
				return old, err
			}
			if n >= 10 {
				return old, domain.Conflict("This run has already saved 10 memories. Update an existing one instead.")
			}
		}
	} else {
		var err error
		old, err = s.Memory(ctx, w.ID)
		if err != nil {
			return old, err
		}
		if old.Version != w.Edit.Version {
			return old, domain.Conflict("This memory changed. Read it again before editing.")
		}
		if by.Kind == domain.ActorAgent && (old.Status != "unconfirmed" || old.Author.Kind != domain.ActorAgent) {
			return old, domain.Conflict("Save a separate memory linked with contradicts instead.")
		}
		if links, err = s.MemoryLinks(ctx, w.ID); err != nil {
			return old, err
		}
	}
	m := old
	now := s.clock.Now()
	m.Version++
	m.UpdatedAt = now
	if create {
		m.ID, m.CreatedAt, m.IncidentID = id.New("mem"), now, w.IncidentID
		m.Status = "unconfirmed"
	}
	switch w.Action {
	case "delete":
		if by.Kind != domain.ActorUser && by.Kind != domain.ActorToken {
			return old, domain.ErrForbidden
		}
		if err := s.execOne(ctx, "DELETE FROM memories WHERE id=?", m.ID); err != nil {
			return old, err
		}
		return m, s.memoryChanged(ctx, p, by, w.Action, m, old, links)
	case "confirm":
		if by.Kind != domain.ActorUser {
			return old, domain.ErrForbidden
		}
	case "retire":
		w.Edit.Retire = true
	case "create", "update":
	default:
		return old, domain.Invalid("action", "choose a memory action")
	}
	if old.Status == "retired" {
		return old, domain.Conflict("This memory is retired. Save a new one instead.")
	}
	if err := s.applyMemoryEdit(ctx, by, w, old, &m); err != nil {
		return old, err
	}
	if err := s.putMemory(ctx, m); err != nil {
		return old, err
	}
	if err := s.editLinks(ctx, p, by, m, w.Edit); err != nil {
		return old, err
	}
	if create {
		n, err := one(ctx, s, scanInt64, "SELECT count(*) FROM memories WHERE status<>'retired'")
		if err != nil {
			return old, err
		}
		if n > 2000 && by.Kind != domain.ActorUser { // notes from runs mustn't stop people adding theirs
			return old, domain.Conflict("Retire a memory first. Firstline can keep 2000 active memories.")
		}
	}
	return m, s.memoryChanged(ctx, p, by, w.Action, m, old, links)
}

var memorySlug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (s *Store) applyMemoryEdit(ctx context.Context, by domain.Actor, w MemoryWrite, old domain.Memory, m *domain.Memory) error {
	edit := w.Edit
	if edit.Title != nil {
		m.Title = redact.Secrets(strings.TrimSpace(*edit.Title))
	}
	if edit.Body != nil {
		m.Body = redact.Secrets(strings.TrimSpace(*edit.Body))
	}
	if edit.Kind != nil {
		m.Kind = *edit.Kind
	}
	if edit.Components != nil {
		// One record always has to fit in what recall can return.
		if len(*edit.Components) > 50 {
			return domain.Invalid("components", "name at most 50")
		}
		m.Components = *edit.Components
	}
	for _, slug := range m.Components {
		if !memorySlug.MatchString(slug) || len(slug) > 64 {
			return domain.Invalid("components", "use component slugs of up to 64 lowercase letters, numbers and single dashes")
		}
		if redact.Secrets(slug) != slug {
			return domain.Invalid("components", "leave out the one that looks like a credential")
		}
	}
	if m.Title == "" || utf8.RuneCountInString(m.Title) > 200 || strings.ContainsRune(m.Title, 0) {
		return domain.Invalid("title", "write 1 to 200 characters")
	}
	if m.Body == "" || utf8.RuneCountInString(m.Body) > 4000 || strings.ContainsRune(m.Body, 0) {
		return domain.Invalid("body", "write 1 to 4000 characters")
	}
	if !slices.Contains([]string{"fact", "cause", "fix", "caution"}, m.Kind) {
		return domain.Invalid("kind", "choose fact, cause, fix or caution")
	}
	changed := m.Title != old.Title || m.Body != old.Body || m.Kind != old.Kind || !slices.Equal(m.Components, old.Components)
	if changed {
		m.Author, m.AuthorName = by, by.ID
		m.WrittenAt = m.UpdatedAt
		if by.Kind == domain.ActorUser {
			name, err := one(ctx, s, scanString, "SELECT name FROM users WHERE id=?", by.ID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			if name != "" {
				m.AuthorName = name
			}
		}
		if by.Kind == domain.ActorToken {
			name, err := one(ctx, s, scanString, "SELECT name FROM api_tokens WHERE id=?", by.ID)
			if err != nil {
				return err
			}
			m.AuthorName = name
		}
		m.Status, m.ConfirmedBy, m.ConfirmedAt = "unconfirmed", nil, nil
	}
	toolCorrection := w.ThroughTool && old.Status == "confirmed" && changed
	if by.Kind == domain.ActorUser && (changed || w.Action == "confirm") && !toolCorrection {
		m.Status, m.ConfirmedBy, m.ConfirmedAt = "confirmed", &by, &m.UpdatedAt
	}
	if m.Components == nil {
		m.Components = []string{}
	}
	if edit.Retire {
		m.Status = "retired"
	}
	return nil
}

func (s *Store) putMemory(ctx context.Context, m domain.Memory) error {
	key := strings.Join(strings.Fields(strings.ToLower(m.Title)), " ")
	if m.Status != "retired" {
		other, err := one(ctx, s, scanString, "SELECT id FROM memories WHERE title_key=? AND id<>? AND status<>'retired'", key, m.ID)
		if err == nil {
			return domain.Conflict("Update %s instead. It already has this title.", other)
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	var confirmed any
	if m.ConfirmedBy != nil {
		confirmed = asJSON(m.ConfirmedBy)
	}
	_, err := s.exec(ctx, `INSERT INTO memories (id,title_key,title,body,kind,components,status,author,author_name,incident_id,confirmed_by,confirmed_at,created_at,updated_at,version,written_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT (id) DO UPDATE SET title_key=excluded.title_key,title=excluded.title,body=excluded.body,
 kind=excluded.kind,components=excluded.components,status=excluded.status,author=excluded.author,author_name=excluded.author_name,
 confirmed_by=excluded.confirmed_by,confirmed_at=excluded.confirmed_at,updated_at=excluded.updated_at,version=excluded.version,written_at=excluded.written_at`,
		m.ID, key, m.Title, m.Body, m.Kind, asJSON(m.Components), m.Status, asJSON(m.Author), m.AuthorName, m.IncidentID, confirmed, msPtr(m.ConfirmedAt), ms(m.CreatedAt), ms(m.UpdatedAt), m.Version, ms(m.WrittenAt))
	return err
}

// memoryChanged records what it takes to undo a change: both versions, and the links that came
// or went. Those asked for can differ from that, and deleting a memory takes all of its links.
func (s *Store) memoryChanged(ctx context.Context, p core.Publisher, by domain.Actor, action string, m, old domain.Memory, before []domain.MemoryLink) error {
	after, err := s.MemoryLinks(ctx, m.ID)
	if err != nil {
		return err
	}
	without := func(list, other []domain.MemoryLink) []domain.MemoryLink {
		return slices.DeleteFunc(slices.Clone(list), func(l domain.MemoryLink) bool { return slices.Contains(other, l) })
	}
	data := map[string]any{"previous": old, "current": m, "added": without(after, before), "removed": without(before, after)}
	if action == "delete" {
		delete(data, "current")
	}
	if err := s.AppendAudit(ctx, by, "memory."+action, "memory", m.ID, m.Title, data); err != nil {
		return err
	}
	return p.Publish(ctx, core.EventMemoryChanged, "", m.ID, nil)
}
