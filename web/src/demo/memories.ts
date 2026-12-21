import type { Memory, MemoryEdit, User } from './db.ts';
import type { Handlers } from './operations.ts';
import { Refusal, type World } from './world.ts';
import { difference, linksOf } from '../lib/config/memory.ts';

export function sampleMemories(at: (age: number) => string): Memory[] {
	const samples: [string, Memory['kind'], string, string][] = [
		[
			'photos',
			'cause',
			'Postgres can fill its own quota',
			'The Photos database stopped at 100 GB while atlas still had 2 TB free. Its dataset has a separate limit.'
		],
		[
			'backups',
			'caution',
			'A retry can overlap the morning copy',
			'The second copy to juno took four hours. Running both at once left the first copy waiting for a lock.'
		],
		[
			'photos',
			'fact',
			'Photos shares all free space on atlas',
			'The database used to grow until the whole pool was full. We found no separate limit on the database.'
		],
		[
			'backups',
			'fact',
			'The nightly copy starts at 02:30',
			'The timer on atlas moved back half an hour to avoid the last film scan.'
		],
		[
			'mail',
			'caution',
			'Queued mail survives an outage',
			'The relay keeps a copy for five days. Restarting it during delivery left duplicate messages last time.'
		],
		[
			'internet',
			'fix',
			'A new lease restored the outside connection',
			'After the modem came back, the router still had the old address. Renewing its lease brought the connection back.'
		],
		[
			'music',
			'cause',
			'Library scans slow down the player',
			'The full scan on atlas used all the available disk bandwidth for nine minutes. Playback recovered when it finished.'
		],
		['backups', 'fact', 'Backups start at 02:00', 'The original timer ran on the hour, just as the film scan finished.']
	];
	return samples.map(([slug, kind, title, body], i) => {
		const stamp = at(i === 0 ? 240000 : i === 1 ? 3600000 : i * 86400000 * 3);
		const priya = { kind: 'user', id: 'usr_priya' } as const;
		return {
			id: 'mem_' + (i + 1),
			title,
			body,
			kind,
			components: [slug],
			status: i < 2 ? 'unconfirmed' : i === 7 ? 'retired' : 'confirmed',
			author: i < 2 ? { kind: 'agent', id: i ? 'rsp_143' : 'rsp_142' } : priya,
			authorName: i < 2 ? 'Responder' : 'Priya',
			confirmedAt: i < 2 ? null : stamp,
			confirmedBy: i < 2 ? { kind: 'system' } : priya,
			createdAt: stamp,
			writtenAt: stamp,
			updatedAt: stamp,
			incidentId: i === 0 ? 'inc_142' : i === 1 ? 'inc_143' : null,
			version: 1,
			lastUsedAt: i === 2 ? at(612000) : i > 2 ? at(259200000) : null,
			useCount: i < 2 ? 0 : 1
		};
	});
}

export function memoryOperations(
	world: World
): Pick<
	Handlers,
	'listMemories' | 'getMemory' | 'createMemory' | 'updateMemory' | 'deleteMemory' | 'confirmMemory' | 'retireMemory'
> {
	const find = (id: string) => world.find(world.db.memories, id);
	function check(id: string, version: number) {
		const m = find(id);
		if (m.version !== version) throw new Refusal(409, 'This memory changed. Read it again before editing.');
		return m;
	}
	function changed(user: User, id: string, action: string) {
		world.audit({ kind: 'user', id: user.id }, 'memory.' + action, 'memory', id);
		world.publish('memory.changed', null, id);
	}
	function save(user: User, m: Memory, edit: MemoryEdit, action: string) {
		if (m.status === 'retired') throw new Refusal(409, 'This memory is retired. Save a new one instead.');
		const db = world.db;
		const key = (s: string) => s.trim().toLowerCase().replace(/\s+/g, ' ');
		const title = (edit.title ?? m.title).trim(),
			body = (edit.body ?? m.body).trim(),
			kind = edit.kind ?? m.kind,
			components = edit.components ?? m.components;
		if (!title || !body) throw new Refusal(422, 'Write a title and an observation.', !title ? 'title' : 'body');
		if (db.memories.some((o) => o.id !== m.id && o.status !== 'retired' && key(o.title) === key(title)))
			throw new Refusal(409, 'Another memory already has this title.');
		const now = world.now(),
			actor = { kind: 'user', id: user.id } as const;
		const wrote =
			action === 'create' ||
			title !== m.title ||
			body !== m.body ||
			kind !== m.kind ||
			JSON.stringify(components) !== JSON.stringify(m.components);
		const links = edit.addLinks ?? [];
		for (const l of links) {
			if (l.targetId === m.id || ![...db.memories, ...db.incidents, ...db.runbooks].some((o) => o.id === l.targetId))
				throw new Refusal(422, 'Choose a different memory, incident or runbook.', 'links');
			if (l.relation === 'supersedes' && !db.memories.some((o) => o.id === l.targetId))
				throw new Refusal(422, 'Only a memory can replace another memory.', 'links');
			const old = l.relation === 'supersedes' && find(l.targetId);
			if (old && old.status !== 'retired' && l.version && l.version !== old.version)
				throw new Refusal(409, `Memory ${old.id} changed. Read it again before replacing it.`);
		}
		if (action === 'create') {
			if (
				db.memories.filter(
					(o) => o.status !== 'retired' && !links.some((l) => l.relation === 'supersedes' && l.targetId === o.id)
				).length >= 2000
			)
				throw new Refusal(409, 'Retire a memory first. Firstline can keep 2000 active memories.');
			db.memories.unshift(m);
		}
		Object.assign(m, { title, body, kind, components, version: m.version + 1, updatedAt: now });
		if (wrote) Object.assign(m, { author: actor, authorName: user.name, writtenAt: now });
		if (wrote || action === 'confirm') Object.assign(m, { confirmedAt: now, confirmedBy: actor, status: 'confirmed' });
		if (edit.retire) m.status = 'retired';
		db.memoryLinks = db.memoryLinks.filter((l) => l.fromId !== m.id || difference([l], edit.removeLinks ?? []).length);
		for (const { relation, targetId } of links) {
			const l = { relation, targetId };
			if (l.relation === 'supersedes') {
				const old = find(l.targetId);
				if (old.status !== 'retired') save(user, old, { version: old.version, retire: true }, 'retire');
			}
			if (
				difference(
					[l],
					db.memoryLinks.filter((x) => x.fromId === m.id)
				).length
			)
				db.memoryLinks.push({ ...l, fromId: m.id });
		}
		changed(user, m.id, action);
		return m;
	}
	return {
		listMemories: ({ query: q }) => {
			const list = world.db.memories
				.filter(
					(m) =>
						(q.status === 'all' || (q.status ? q.status === m.status : m.status !== 'retired')) &&
						(!q.kind || m.kind === q.kind) &&
						(!q.component || m.components.includes(q.component)) &&
						(!q.words ||
							String(q.words)
								.toLowerCase()
								.split(/\s+/)
								.some((w) => (m.title + ' ' + m.body).toLowerCase().includes(w)))
				)
				.sort(
					(a, b) => Number(b.status === 'confirmed') - Number(a.status === 'confirmed') || b.createdAt.localeCompare(a.createdAt)
				);
			if (q.before && !list.some((m) => m.id === q.before))
				throw new Refusal(409, 'The last memory of the previous page changed or was deleted. Start again from the first page.');
			const start = q.before ? list.findIndex((m) => m.id === q.before) + 1 : 0;
			return list.slice(start, start + (q.limit ?? 50)).map((m) => ({
				...m,
				contradictions: linksOf(m.id, world.db.memoryLinks).flatMap((l) => {
					if (l.relation !== 'contradicts') return [];
					const other = world.db.memories.find((o) => o.id === l.other && o.status !== 'retired');
					return other ? [{ id: other.id, title: other.title, incoming: l.incoming }] : [];
				})
			}));
		},
		getMemory: ({ path: { id } }) => ({
			memory: find(id),
			links: world.db.memoryLinks.filter((l) => l.fromId === id || l.targetId === id)
		}),
		createMemory: ({ user, body: { links = [], incidentId, ...fields } }) => {
			const now = world.now(),
				actor = { kind: 'user', id: user.id } as const;
			return save(
				user,
				{
					components: [],
					...fields,
					id: world.id('mem'),
					author: actor,
					authorName: user.name,
					confirmedAt: now,
					confirmedBy: actor,
					createdAt: now,
					writtenAt: now,
					updatedAt: now,
					incidentId: incidentId ?? null,
					version: 0,
					lastUsedAt: null,
					useCount: 0,
					status: 'confirmed'
				},
				{ version: 0, addLinks: links },
				'create'
			);
		},
		updateMemory: ({ user, path, body }) => save(user, check(path.id, body.version), body, 'update'),
		confirmMemory: ({ user, path, body }) => save(user, check(path.id, body.version), body, 'confirm'),
		retireMemory: ({ user, path, body }) => save(user, check(path.id, body.version), { ...body, retire: true }, 'retire'),
		deleteMemory: ({ user, path: { id }, query }) => {
			check(id, query.version);
			world.remove(world.db.memories, id);
			world.db.memoryLinks = world.db.memoryLinks.filter((l) => l.fromId !== id && l.targetId !== id);
			changed(user, id, 'delete');
		}
	};
}
