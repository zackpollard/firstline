import type { Db } from './db.ts';

/** What a new install has before anyone signed in: the first admin's account, the rules it starts with, and nothing to watch. */
export function fresh(db: Db): Db {
	const { statusPage, responder } = db.settings;
	const starting = ['read', 'restart', 'write', 'dangerous'].map((id) => `pol_${id}`);
	return {
		...(Object.fromEntries(
			Object.entries(db).map(([name, value]) => [name, Array.isArray(value) ? [] : value])
		) as unknown as Db),
		setupNeeded: true,
		monitorRuns: {},
		comparedWith: {},
		users: db.users.filter((u) => u.id === 'usr_priya').map((u) => ({ ...u, ssoLinked: false, hours: [] })),
		sessions: db.sessions.filter((s) => s.userId === 'usr_priya').slice(0, 1),
		sources: db.sources.filter((s) => s.kind === 'builtin').map((s) => ({ ...s, lastSeenAt: null })),
		policyRules: db.policyRules.filter((r) => starting.includes(r.id)).map((r, position) => ({ ...r, position })),
		settings: {
			...db.settings,
			statusPage: {
				...statusPage,
				...{
					title: 'Status',
					description: '',
					supportUrl: '',
					timezone: 'UTC',
					subscriptions: false,
					neverSay: [],
					privateMatches: []
				}
			},
			responder: { ...responder, enabled: false, mode: 'observe', maxCostUsd: 0, instructions: '' },
			publish: { targets: [] },
			managed: {}
		},
		responder: {
			ready: false,
			running: 0,
			engines: db.responder.engines.map((e) =>
				e.name === 'claude-code'
					? { ...e, installed: false, installing: false, signedIn: false, signInMethod: '', version: '', installLog: '' }
					: { ...e, signedIn: false, signInMethod: '' }
			)
		}
	};
}
