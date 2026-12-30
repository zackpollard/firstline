package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// fromPlugin selects the columns of a domain.FromPlugin for the rows of a table.
func fromPlugin(kind, table string) string {
	from := ` FROM plugin_items i JOIN plugins p ON p.id = i.plugin_id WHERE i.kind = '` + kind + `' AND i.item_id = ` + table + `.id AND NOT ` + table + `.managed`
	return `, COALESCE((SELECT i.plugin_id` + from + `), ''), EXISTS(SELECT 1` + from + ` AND NOT p.enabled)`
}

const pluginCols = `id, version, sha256, file, grant_enc, origin, before_file, before_grant_enc, enabled, managed, created_at, updated_at`

func scanPlugin(r scanner) (v domain.Plugin, err error) {
	err = r.Scan(&v.ID, &v.Version, &v.SHA256, &v.File, &v.GrantEnc, &v.Origin, &v.BeforeFile, &v.BeforeGrantEnc, &v.Enabled, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt})
	return v, err
}

func (s *Store) Plugins(ctx context.Context) ([]domain.InstalledPlugin, error) {
	return all(ctx, s, func(r scanner) (v domain.InstalledPlugin, err error) {
		err = r.Scan(&v.ID, &v.SHA256, &v.GrantEnc, &v.Enabled, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt})
		return v, err
	}, `SELECT id, sha256, grant_enc, enabled, managed, created_at, updated_at FROM plugins ORDER BY id`)
}

func (s *Store) Plugin(ctx context.Context, pluginID string) (domain.Plugin, error) {
	return one(ctx, s, scanPlugin, `SELECT `+pluginCols+` FROM plugins WHERE id = ?`, pluginID)
}

func (s *Store) PutPlugin(ctx context.Context, v *domain.Plugin) error {
	now := s.clock.Now()
	if v.CreatedAt.IsZero() {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	_, err := s.exec(ctx, `INSERT INTO plugins (`+pluginCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET version = excluded.version, sha256 = excluded.sha256, file = excluded.file, grant_enc = excluded.grant_enc,
			origin = excluded.origin, before_file = excluded.before_file, before_grant_enc = excluded.before_grant_enc, enabled = excluded.enabled,
			managed = excluded.managed, updated_at = excluded.updated_at`,
		v.ID, v.Version, v.SHA256, v.File, v.GrantEnc, v.Origin, v.BeforeFile, v.BeforeGrantEnc, v.Enabled, v.Managed, ms(v.CreatedAt), ms(v.UpdatedAt))
	return err
}

// DeletePlugin forgets a plugin. What was copied from it stays, and belongs to nobody but its owner.
func (s *Store) DeletePlugin(ctx context.Context, pluginID string) error {
	return s.execOne(ctx, `DELETE FROM plugins WHERE id = ?`, pluginID)
}

const pluginItemCols = `plugin_id, kind, name, item_id, sha256, source_sha256, previous`

// PluginItems lists what came from a plugin, or from all of them without an ID.
func (s *Store) PluginItems(ctx context.Context, pluginID string) ([]domain.PluginItem, error) {
	return all(ctx, s, func(r scanner) (v domain.PluginItem, err error) {
		err = r.Scan(&v.PluginID, &v.Kind, &v.Name, &v.ItemID, &v.SHA256, &v.SourceSHA256, &v.Previous)
		return v, err
	}, `SELECT `+pluginItemCols+` FROM plugin_items WHERE plugin_id = ? OR ? = '' ORDER BY plugin_id, kind, name`, pluginID, pluginID)
}

func (s *Store) PutPluginItem(ctx context.Context, v domain.PluginItem) error {
	_, err := s.exec(ctx, `INSERT INTO plugin_items (`+pluginItemCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (plugin_id, kind, name) DO UPDATE SET item_id = excluded.item_id, sha256 = excluded.sha256, source_sha256 = excluded.source_sha256, previous = excluded.previous`,
		v.PluginID, v.Kind, v.Name, v.ItemID, v.SHA256, v.SourceSHA256, v.Previous)
	return err
}

// ForgetPluginItem ends what ties an item to its plugin. Requests and secrets need it, because they
// go by their name, and somebody may give that to one of their own later.
func (s *Store) ForgetPluginItem(ctx context.Context, kind, itemID string) error {
	_, err := s.exec(ctx, `DELETE FROM plugin_items WHERE kind = ? AND item_id = ?`, kind, itemID)
	return err
}

// RenamePluginItem follows an item that goes by its name to its new one.
func (s *Store) RenamePluginItem(ctx context.Context, kind, from, to string) error {
	_, err := s.exec(ctx, `UPDATE plugin_items SET item_id = ? WHERE kind = ? AND item_id = ?`, to, kind, from)
	return err
}

// FromPlugins says for the items of a kind, by their ID, which plugin each came from.
func (s *Store) FromPlugins(ctx context.Context, kind string) (map[string]domain.FromPlugin, error) {
	type row struct {
		item string
		from domain.FromPlugin
	}
	rows, err := all(ctx, s, func(r scanner) (v row, err error) {
		err = r.Scan(&v.item, &v.from.Plugin, &v.from.Paused)
		return v, err
	}, `SELECT i.item_id, i.plugin_id, NOT p.enabled FROM plugin_items i JOIN plugins p ON p.id = i.plugin_id WHERE i.kind = ?`, kind)
	from := map[string]domain.FromPlugin{}
	for _, r := range rows {
		from[r.item] = r.from
	}
	return from, err
}
