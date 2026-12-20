import type { AuditEntry, Db } from './db.ts';

/** What people called the object of an audit entry when it happened. Empty for what has no name, as on the server. */
export function nameOf(db: Db, kind: string, id: string): string {
	if (kind === 'secret' || kind === 'settings') return id;
	if (kind === 'session' || kind === 'subscription' || kind === 'rota_override') return '';
	for (const list of Object.values(db)) {
		if (!Array.isArray(list)) continue;
		const found = (list as { id?: string; name?: string; title?: string }[]).find((it) => it.id === id);
		if (found) return found.name ?? found.title ?? '';
	}
	return '';
}

export const withNames = (db: Db): Db => ({
	...db,
	audit: db.audit.map((entry): AuditEntry => ({
		...entry,
		objectName: entry.objectName || nameOf(db, entry.objectKind, entry.objectId)
	}))
});
