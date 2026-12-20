import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Waiting } from './db.ts';
import { PASSWORD, SETUP_TOKEN } from './operations.ts';
import { createDemo, routes } from './server.ts';
import openapi from '../../openapi.json' with { type: 'json' };
import { problems } from './validate.ts';

const url = (path: string) => `http://localhost/api/v1${path}`;

describe('the demo API', () => {
	let demo: ReturnType<typeof createDemo>;
	beforeEach(() => {
		demo = createDemo();
	});
	const fakeTime = () => {
		demo.stop();
		vi.useFakeTimers();
		demo = createDemo();
	};
	afterEach(() => {
		demo.stop();
		vi.useRealTimers();
	});

	const get = async <T>(path: string) => (await demo.fetch(new Request(url(path)))).json() as Promise<T>;
	const send = (method: string, path: string, body?: object) =>
		demo.fetch(new Request(url(path), { method, ...(body && { body: JSON.stringify(body) }) }));

	it('answers every read with what openapi.json promises', async () => {
		const ids: Record<string, string> = {
			incidents: '142',
			components: 'cmp_photos',
			checks: 'chk_photos-website',
			maintenance: 'mnt_vega',
			users: 'usr_priya',
			toolcalls: 'tcl_2',
			'mcp-servers': 'mcp_storage'
		};
		const reads = routes.filter((route) => route.method === 'GET');
		expect(reads.length).toBeGreaterThan(30);
		for (const route of reads) {
			const template = Object.entries(openapi.paths).find(
				([, methods]) => 'get' in methods && methods.get.operationId === route.operation
			)![0];
			const path = template.replace(/^\/api\/v1\/([^/]+)\/\{id\}/, (_, kind: string) => `/api/v1/${kind}/${ids[kind]}`);
			const response = await demo.fetch(new Request(`http://localhost${path}`));
			expect(response.status, path).toBe(200);
			const pointer = `/paths/${template.replaceAll('/', '~1').replaceAll('{', '%7B').replaceAll('}', '%7D')}/get/responses/200/content/application~1json/schema`;
			expect(problems(pointer, await response.json()), path).toEqual([]);
		}
	});

	it('only mentions things that exist', () => {
		const { db } = demo.world;
		const everything = JSON.stringify(db);
		const known = new Set([...everything.matchAll(/"(?:id|targetId)":"([a-z]{3}_[^"]+)"/g)].map((match) => match[1]!));
		const mentioned = new Set(
			[...everything.matchAll(/"((?:usr|cmp|grp|src|chk|inc|rsp|run|tcl|qst|pag|rot|esc|chn|pol|mnt|upd|mon)_[^"]+)"/g)].map(
				(match) => match[1]!
			)
		);
		expect([...mentioned].filter((id) => !known.has(id))).toEqual([]);
	});

	it('shows statuses that follow from its checks and incidents', () => {
		const before = demo.world.db.components.map((c) => [c.name, c.status]);
		demo.world.recompute();
		expect(demo.world.db.components.map((c) => [c.name, c.status])).toEqual(before);
	});

	it('refuses what a role may not do', async () => {
		demo.world.db.users[0] = { ...demo.world.db.users[0]!, role: 'viewer' };
		const response = await send('POST', '/pages/pag_142/ack');
		expect(response.status).toBe(403);
	});

	it('checks bodies like the server', async () => {
		const response = await send('POST', '/incidents', { title: '', severity: 'huge' });
		expect(response.status).toBe(422);
		const { errors } = (await response.json()) as { errors: { location: string; message: string }[] };
		expect(errors).toContainEqual({ location: 'body.title', message: 'expected length >= 1' });
		expect(errors.map((e) => e.location)).toContain('body.severity');
	});

	it('signs in and sets up', async () => {
		vi.useFakeTimers();
		const answer = async (promise: Promise<Response>) => {
			await vi.advanceTimersByTimeAsync(500);
			return (await promise).status;
		};
		const { email } = demo.world.db.users.find((user) => user.id === 'usr_tom')!;
		expect(await answer(send('POST', '/auth/login', { email, password: 'wrong' }))).toBe(422);
		expect(await answer(send('POST', '/auth/login', { email, password: PASSWORD }))).toBe(200);

		await demo.fetch(new Request('http://localhost/api/demo/setup', { method: 'POST' }));
		expect((await demo.fetch(new Request(url('/me')))).status).toBe(401);
		const account = { name: 'Ada', email: 'ada@example.com', password: 'correct horse battery', timezone: 'UTC' };
		expect(await answer(send('POST', '/auth/setup', { ...account, token: 'wrong' }))).toBe(422);
		expect(await answer(send('POST', '/auth/setup', { ...account, token: SETUP_TOKEN }))).toBe(200);
		expect((await demo.fetch(new Request(url('/me')))).status).toBe(200);
	});

	it('carries the incident through to the end once the approval is given', async () => {
		vi.useFakeTimers();
		const { approvals } = await get<Waiting>('/waiting');
		expect((await send('POST', `/toolcalls/${approvals[0]!.id}/decide`, { approve: true })).status).toBe(200);
		expect((await send('POST', `/toolcalls/${approvals[0]!.id}/decide`, { approve: true })).status).toBe(409);
		await vi.advanceTimersByTimeAsync(20_000);
		expect(demo.world.incident('142').status).toBe('monitoring');
		expect(demo.world.find(demo.world.db.components, 'cmp_photos').status).toBe('operational');

		expect((await send('POST', '/incidents/inc_142/status', { status: 'resolved' })).status).toBe(200);
		expect(await get<Waiting>('/waiting')).toEqual({ approvals: [], questions: [], pages: [] });
	});

	it('keeps an impact that was set by hand until someone clears it', async () => {
		const part = () => demo.world.incident('142').components.find((c) => c.componentId === 'cmp_photos')!;
		const set = (impact: string) => send('PUT', '/incidents/inc_142/components/cmp_photos', { impact });
		expect(part()).toMatchObject({ impact: 'outage', checkImpact: 'outage', manualImpact: null });
		await set('degraded');
		expect(part()).toMatchObject({ impact: 'outage', manualImpact: 'degraded' });
		for (const check of demo.world.db.checks.filter((c) => c.incidentId === 'inc_142')) demo.world.setCheck(check.id, 'ok', 'OK');
		expect(part()).toMatchObject({ impact: 'degraded', checkImpact: 'none', worstImpact: 'outage', recoveredAt: null });
		expect(demo.world.find(demo.world.db.components, 'cmp_photos').status).toBe('degraded');
		await set('none');
		expect(part()).toMatchObject({ impact: 'none', manualImpact: null, worstImpact: 'outage' });
		expect(part().recoveredAt).not.toBeNull();
	});

	it('leaves the rules from files alone, and keeps the IDs of the rest', async () => {
		const { db } = demo.world;
		db.checkRules = db.checkRules.map((r, i) => ({ ...r, managed: i === 0 }));
		const [file, second, third] = db.checkRules.map((r) => r.id);
		const sent = [{ id: third, matchName: 'x*' }, { matchName: 'new*' }, { id: file, matchName: 'changed' }];
		const saved = (await (await send('PUT', '/check-rules', sent)).json()) as { id: string; matchName: string }[];
		expect(saved.map((r) => r.matchName)).toEqual(['Mail*', 'x*', 'new*']);
		expect(saved.slice(0, 2).map((r) => r.id)).toEqual([file, third]);
		expect(saved.some((r) => r.id === second)).toBe(false);
	});

	it('refuses an approval that came too late, or that policy now forbids', async () => {
		fakeTime();
		const approval = (await get<Waiting>('/waiting')).approvals[0]!;
		demo.world.db.policyRules = demo.world.db.policyRules.map((r) => (r.id === 'pol_write' ? { ...r, effect: 'deny' } : r));
		expect((await send('POST', `/toolcalls/${approval.id}/decide`, { approve: true })).status).toBe(409);
		const heard = vi.fn();
		demo.world.subscribe(undefined, (event) => heard(event.type));
		vi.setSystemTime(Date.parse(approval.expiresAt!) + 1);
		vi.advanceTimersByTime(2_000);
		expect(heard).toHaveBeenCalledWith('toolcall.changed');
		expect((await get<Waiting>('/waiting')).approvals).toEqual([]);
		expect((await send('POST', `/toolcalls/${approval.id}/decide`, { approve: true })).status).toBe(409);
	});

	it('keeps internal names and text out of what the public reads', async () => {
		const parts = [
			{ componentId: 'cmp_atlas', impact: 'outage' },
			{ componentId: 'cmp_files', impact: 'outage' }
		];
		const mixed = (await (
			await send('POST', '/incidents', { title: 'Slow disks', severity: 'major', components: parts })
		).json()) as { id: string };
		expect(demo.world.db.updates.filter((u) => u.incidentId === mixed.id).map((u) => u.body)).toEqual([
			"We're investigating a problem with Files."
		]);

		const internal = await send('POST', '/incidents', {
			title: 'Spare disk',
			severity: 'minor',
			public: false,
			update: 'Only for us.'
		});
		expect(internal.status).toBe(200);
		const { id } = (await internal.json()) as { id: string };
		expect(demo.world.db.updates.some((u) => u.incidentId === id)).toBe(false);
		expect(demo.world.db.timeline.some((e) => e.incidentId === id && e.body === 'Only for us.')).toBe(true);
	});

	it('streams events, and those missed since the last one', async () => {
		const read = async (headers = {}) => {
			const abort = new AbortController();
			const response = await demo.fetch(new Request(url('/stream'), { headers, signal: abort.signal }));
			demo.world.publish('settings.changed');
			const reader = response.body!.getReader();
			const text = new TextDecoder();
			let all = '';
			while (!all.includes('settings.changed')) all += text.decode((await reader.read()).value);
			abort.abort();
			return all;
		};
		demo.world.publish('runner.changed');
		expect(await read()).not.toContain('runner.changed');
		expect(await read({ 'last-event-id': '0' })).toContain('runner.changed');
	});
});
