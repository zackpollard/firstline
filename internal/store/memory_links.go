package store

import (
	"context"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Store) editLinks(ctx context.Context, p core.Publisher, by domain.Actor, m domain.Memory, e domain.MemoryEdit) error {
	for _, l := range e.RemoveLinks {
		if _, err := s.exec(ctx, `DELETE FROM memory_links WHERE from_id=? AND relation=? AND COALESCE(memory_id,incident_id,runbook_id)=?`, m.ID, l.Relation, l.TargetID); err != nil {
			return err
		}
	}
	for _, l := range e.AddLinks {
		if !slices.Contains([]string{"relates_to", "explains", "fixed_by", "contradicts", "supersedes"}, l.Relation) || l.TargetID == m.ID {
			return domain.Invalid("links", "choose a relation and a different target")
		}
		var memory, incident, book any
		if l.Relation == "supersedes" && (!strings.HasPrefix(l.TargetID, "mem_") || m.Status == "retired") {
			return domain.Invalid("links", "only an active memory can supersede another memory")
		}
		switch {
		case strings.HasPrefix(l.TargetID, "mem_"):
			target, err := s.Memory(ctx, l.TargetID)
			if err != nil {
				return err
			}
			if by.Kind == domain.ActorAgent && target.Status == "confirmed" && l.Relation != "contradicts" {
				return domain.Conflict("Use contradicts to challenge a confirmed memory.")
			}
			if l.Relation == "supersedes" && target.Status != "retired" {
				// Retiring through a link needs what retiring directly does.
				if l.Version == 0 && by.Kind != domain.ActorUser {
					return domain.Invalid("links", "to supersede %s, give the version of it you read", target.ID)
				}
				if l.Version != 0 && l.Version != target.Version {
					return domain.Conflict("Memory %s changed. Read it again before replacing it.", target.ID)
				}
				if _, err = s.writeMemory(ctx, p, by, MemoryWrite{Action: "retire", ID: target.ID, Edit: domain.MemoryEdit{Version: target.Version}}); err != nil {
					return err
				}
			}
			memory = l.TargetID
		case strings.HasPrefix(l.TargetID, "inc_"):
			incident = l.TargetID
		case strings.HasPrefix(l.TargetID, "rbk_"):
			book = l.TargetID
		default:
			return domain.Invalid("links", "use a memory, incident or runbook ID")
		}
		if _, err := s.exec(ctx, `INSERT INTO memory_links (from_id,relation,memory_id,incident_id,runbook_id) VALUES (?,?,?,?,?) ON CONFLICT DO NOTHING`, m.ID, l.Relation, memory, incident, book); err != nil {
			return err
		}
	}
	return nil
}
