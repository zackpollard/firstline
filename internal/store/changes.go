package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type Change struct {
	domain.RepositoryChange
	RepositoryID, PatchEnc string
	Address                string // the same for every connection to a repository
	Next, Revision         int64
}

const (
	changeCols = "details,repository_id,address,patch_enc,next_poll,revision"
	liveChange = "state IN ('waiting','starting','running')"
)

func scanChange(r scanner) (v Change, err error) {
	err = r.Scan(jsonCol{&v.RepositoryChange}, &v.RepositoryID, &v.Address, &v.PatchEnc, &v.Next, &v.Revision)
	return
}

func (s *Store) Change(ctx context.Context, id string) (Change, error) {
	return one(ctx, s, scanChange, "SELECT "+changeCols+" FROM repository_changes WHERE id=?", id)
}

func (s *Store) IncidentChanges(ctx context.Context, id string) ([]Change, error) {
	return all(ctx, s, scanChange, "SELECT "+changeCols+" FROM repository_changes WHERE incident_id=? ORDER BY id", id)
}

func (s *Store) InsertRepositoryChange(ctx context.Context, incident string, c Change) error {
	n, err := s.exec(ctx, `INSERT INTO repository_changes(id,repository_id,address,incident_id,state,details,patch_enc) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, c.ID, c.RepositoryID, c.Address, incident, c.State, asJSON(c.RepositoryChange), c.PatchEnc)
	if err != nil || n != 0 {
		return err
	}
	other, err := one(ctx, s, scanChange, "SELECT "+changeCols+" FROM repository_changes WHERE address=? AND "+liveChange, c.Address)
	if err != nil {
		return err
	}
	return domain.Conflict("The change %q is %s. Wait for it to finish.", other.Title, other.State)
}

// OrphanedChanges are still live although their calls are over. A leader of a version without
// changes ends calls that way during an upgrade.
func (s *Store) OrphanedChanges(ctx context.Context) ([]Change, error) {
	return all(ctx, s, scanChange, "SELECT "+changeCols+" FROM repository_changes WHERE "+liveChange+
		" AND NOT EXISTS (SELECT 1 FROM tool_calls t WHERE t.id=repository_changes.id AND t.status IN ('pending_approval','approved','running'))")
}

// MoveChange also claims the next poll. A stale worker cannot overwrite a later result.
func (s *Store) MoveChange(ctx context.Context, c Change, next time.Time) error {
	return s.moveToolCall(ctx, `UPDATE repository_changes SET state=?, details=?,next_poll=?,revision=revision+1 WHERE id=? AND revision=?`, c.State, asJSON(c.RepositoryChange), next.UnixMilli(), c.ID, c.Revision)
}
