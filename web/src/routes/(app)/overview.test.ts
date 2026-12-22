import { describe, expect, it } from 'vitest';
import type {
	Channel,
	Component,
	Incident,
	Maintenance,
	OnCall,
	Page,
	PageDelivery,
	Run,
	Runner,
	Source
} from '#lib/api/index.ts';
import {
	besidesFirstSteps,
	firstSteps,
	gaps,
	isAnythingWrong,
	mayBePaged,
	planned,
	unattended,
	unheard,
	type Gap,
	type Setup
} from './overview.ts';

const component = (name: string, status: Component['status'], extra: Partial<Component> = {}) =>
	({ id: name, name, status, critical: false, public: true, position: 0, ...extra }) as Component;
const incident = (id: string, status: Incident['status'], ownerKind: Incident['ownerKind'] = 'agent') =>
	({ id, status, ownerKind }) as Incident;

describe('isAnythingWrong', () => {
	const answer = (components: Component[], incidents: Incident[] = []) =>
		isAnythingWrong({ components, incidents, maintenance: [] });

	it('leads with what is down, the most important first', () => {
		const it = answer([
			component('atlas', 'outage', { public: false }),
			component('Files', 'outage'),
			component('Photos', 'outage', { critical: true }),
			component('Backups', 'degraded')
		]);
		expect(it).toMatchObject({ says: 'Photos, Files and atlas are down.', also: 'Backups is degraded.', tone: 'bad' });
	});

	it('has a calm answer when nothing is', () => {
		expect(answer([component('Mail', 'operational')])).toMatchObject({ says: 'Everything works.', also: '', tone: 'ok' });
		expect(answer([component('Mail', 'operational'), component('Printer', 'maintenance')]).also).toBe(
			'Printer is under maintenance.'
		);
		expect(answer([component('Mail', 'operational')], [incident('a', 'monitoring')])).toMatchObject({
			says: 'Everything works.',
			also: '1 incident looks fixed and is being watched.'
		});
	});

	it("doesn't call it fine while an incident is open that no component shows", () => {
		expect(
			answer([component('Mail', 'operational')], [incident('a', 'investigating'), incident('b', 'monitoring')])
		).toMatchObject({
			says: '2 incidents are open.',
			tone: 'warn'
		});
	});

	it('says that nothing is watched in a new install, and not that all is well', () => {
		expect(answer([]).says).toBe('There are no components yet.');
	});
});

it('finds incidents that nobody works on', () => {
	const runs = [
		{ incidentId: 'a', endedAt: null },
		{ incidentId: 'b', endedAt: '2026-12-20T00:00:00Z' }
	] as Run[];
	const open = [
		incident('a', 'triggered'),
		incident('b', 'investigating'),
		incident('c', 'identified', 'user'),
		incident('d', 'triggered', 'none')
	];
	expect(unattended(open, runs).map((i) => i.id)).toEqual(['b', 'd']);
});

it('finds pages that nobody heard, the worst incident first', () => {
	const now = Date.parse('2026-12-20T03:10:00Z');
	const page = (incidentId: string, status: Page['status']) =>
		({ id: `pag_${incidentId}`, incidentId, status, createdAt: '2026-12-20T03:00:00Z', nextAt: null, endedAt: null }) as Page;
	const about = (id: string, number: number, severity: Incident['severity']) => ({ id, number, severity }) as Incident;
	const incidents = [about('a', 1, 'minor'), about('b', 2, 'critical'), about('c', 3, 'major'), about('d', 4, 'major')];
	const sent = new Map([
		['pag_b', [{ status: 'failed', channelKind: 'ntfy', error: 'no route to host', createdAt: '' } as PageDelivery]],
		['pag_c', [{ status: 'sent' } as PageDelivery]]
	]);
	const pages = [page('a', 'exhausted'), page('b', 'active'), page('c', 'active'), page('d', 'held')];
	expect(unheard(pages, (p) => sent.get(p.id) ?? [], incidents, now).map((it) => [it.incident?.number, it.news.says])).toEqual([
		[2, 'Nobody has been told.'],
		[1, 'Nobody has answered.']
	]);
	// Until it's known how the messages went, only a page that's over counts.
	expect(unheard(pages, () => undefined, incidents, now).map((it) => it.incident?.number)).toEqual([1]);
});

describe('gaps', () => {
	const channel = (extra: Partial<Channel> = {}) =>
		({ id: 'ch', name: 'Phone', enabled: true, lastError: '', testedAt: '2026-12-01T00:00:00Z', ...extra }) as Channel;
	const person = (channels: number) => ({
		userId: 'u',
		viaRotaId: null,
		inHours: true,
		nextHours: null,
		channels,
		urgentChannels: channels
	});
	const onCall = (channels: number, isDefault = true) =>
		({
			rotas: [],
			overrides: [],
			policies: [{ id: 'p', isDefault, steps: [{ targets: [], waitMinutes: 5 }] }],
			now: [{ policyId: isDefault ? 'p' : '', heldUntil: null, steps: [{ people: [person(channels)] }] }]
		}) as unknown as OnCall;
	const now = Date.parse('2026-12-20T12:00:00Z');
	const runner = (extra: Partial<Runner>) =>
		({ id: 'r', name: 'vega', online: false, revokedAt: null, lastSeenAt: '2026-12-18T12:00:00Z', ...extra }) as Runner;
	const good: Setup = {
		overview: {
			components: [component('Mail', 'operational')],
			unmapped: 0,
			responder: { ready: true, running: 0, engines: [] }
		},
		settings: { responder: { enabled: true } } as Setup['settings'],
		channels: [channel()],
		onCall: onCall(1),
		runners: [runner({ online: true })],
		now
	};
	const ids = (changes: Partial<Setup>) => gaps({ ...good, ...changes }).map((gap) => gap.id);

	it('finds nothing in a complete setup, and claims nothing before it knows', () => {
		expect(ids({})).toEqual([]);
		expect(ids({ channels: undefined, onCall: undefined, runners: undefined, settings: undefined })).toEqual([]);
	});

	it('passes on why the responder is not ready, unless it was turned off on purpose', () => {
		const responder = { ready: false, running: 0, engines: [], problem: "Claude Code isn't signed in." };
		expect(gaps({ ...good, overview: { ...good.overview, responder } })[0]!.says).toBe(
			"The responder can't take incidents. Claude Code isn't signed in."
		);
		expect(
			ids({ overview: { ...good.overview, responder }, settings: { responder: { enabled: false } } as Setup['settings'] })
		).toEqual(['off']);
	});

	it('notices when someone cannot be reached', () => {
		expect(ids({ channels: [] })).toEqual(['unreachable']);
		expect(ids({ channels: [channel({ enabled: false })] })).toEqual(['unreachable']);
		expect(gaps({ ...good, channels: [channel({ lastError: 'Telegram answered 403' })] })[0]!.tone).toBe('bad');
		expect(gaps({ ...good, channels: [channel({ testedAt: null })] })[0]!.fix).toBe('Test it');
		expect(ids({ onCall: onCall(0) })).toEqual(['nobody']);
		expect(ids({ onCall: onCall(1, false) })).toEqual(['policy']);
	});

	it('looks at the policies of components too, and at who only gets urgent pages', () => {
		const own = (ways: { channels: number; urgentChannels: number }) => {
			const calls = onCall(1);
			const policy = { ...calls.policies[0]!, id: 'own', name: 'House alarms', isDefault: false };
			const people = [{ ...person(1), ...ways }];
			return {
				overview: { ...good.overview, components: [component('Lights', 'operational', { escalationPolicyId: 'own' })] },
				onCall: {
					...calls,
					policies: [...calls.policies, policy],
					now: [...calls.now, { policyId: 'own', heldUntil: null, steps: [{ people }] }]
				}
			};
		};
		expect(ids(own({ channels: 1, urgentChannels: 1 }))).toEqual([]);
		const [unreachable] = gaps({ ...good, ...own({ channels: 0, urgentChannels: 0 }) });
		expect(unreachable).toMatchObject({ id: 'nobody-own', tone: 'bad', to: 'on-call/escalation' });
		expect(unreachable!.says).toBe(
			'Nobody in the escalation policy House alarms can be paged, so nobody would hear about Lights.'
		);
		expect(gaps({ ...good, ...own({ channels: 0, urgentChannels: 1 }) })[0]).toMatchObject({
			id: 'urgent-only-own',
			tone: 'warn'
		});
		// A policy that nothing uses is nobody's problem.
		expect(ids({ onCall: own({ channels: 0, urgentChannels: 0 }).onCall })).toEqual([]);
	});

	it('names hosts that went quiet, but not those that only just did or were cut off', () => {
		expect(gaps({ ...good, runners: [runner({})] })[0]!.says).toMatch(/vega has been gone for 2d/);
		expect(
			ids({ runners: [runner({ lastSeenAt: '2026-12-20T11:55:00Z' }), runner({ revokedAt: '2026-12-19T00:00:00Z' })] })
		).toEqual([]);
	});

	it('puts the worst first', () => {
		expect(ids({ overview: { ...good.overview, unmapped: 3 }, runners: [runner({})], channels: [] })).toEqual([
			'unreachable',
			'r',
			'unmapped'
		]);
	});
});

it('lists work under way before what is next', () => {
	const work = (id: string, status: Maintenance['status'], startsAt: string) => ({ id, status, startsAt }) as Maintenance;
	expect(
		planned([
			work('later', 'scheduled', '3'),
			work('next', 'scheduled', '2'),
			work('now', 'active', '1'),
			work('over', 'completed', '0')
		]).map((m) => m.id)
	).toEqual(['now', 'next', 'later']);
});

it('ticks off the first steps of a new install', () => {
	const nothing = { components: [], unmapped: 0, responder: { ready: false, running: 0, engines: [] } };
	const done = (extra: Partial<Parameters<typeof firstSteps>[0]>) =>
		firstSteps({
			...{ overview: nothing, settings: undefined, channels: undefined, runners: undefined, sources: undefined },
			...extra
		}).flatMap((step) => (step.done ? [step.to] : []));
	expect(done({})).toEqual([]);
	expect(done({ sources: [{ kind: 'builtin' } as Source], channels: [{ enabled: false } as Channel] })).toEqual([]);
	expect(done({ channels: [{ enabled: true, lastError: 'No such topic' } as Channel] })).toEqual([]);
	expect(
		done({
			sources: [{ kind: 'kuma' } as Source],
			channels: [{ enabled: true } as Channel],
			runners: [{ revokedAt: null } as Runner]
		})
	).toEqual(['signals/monitors', 'me', 'responder/runners']);
	expect(done({ sources: [{ kind: 'builtin', lastSeenAt: '2026-12-20T03:00:00Z' } as Source] })).toEqual(['signals/monitors']);
});

it('knows who can be paged', () => {
	const onCall = {
		rotas: [{ members: ['on-rota'] }],
		overrides: [{ userId: 'covers' }],
		policies: [{ steps: [{ targets: [{ kind: 'user', id: 'in-policy' }] }] }]
	} as unknown as OnCall;
	const may = (id: string, role: 'viewer' | 'admin' = 'viewer') => mayBePaged({ id, role }, onCall);
	expect(['on-rota', 'covers', 'in-policy'].map((id) => may(id))).toEqual([true, true, true]);
	expect([may('someone'), may('someone', 'admin')]).toEqual([false, true]);
	expect(mayBePaged({ id: 'on-rota', role: 'viewer' }, undefined)).toBe(false);
});

it('still says what is broken while the first steps are there', () => {
	const gap = (id: string) => ({ id }) as Gap;
	const left = (...ids: string[]) => besidesFirstSteps(ids.map(gap)).map((g) => g.id);
	expect(left('components', 'unreachable', 'off', 'nobody', 'policy')).toEqual([]);
	expect(left('components', 'chn_phone', 'nobody', 'run_vega')).toEqual(['chn_phone', 'nobody', 'run_vega']);
});
