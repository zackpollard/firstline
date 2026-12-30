import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Incident, Waiting, MemoryDetail, ComponentDetail, Room, AppProblem, Check, Monitor } from './db.ts';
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
			memories: 'mem_1',
			components: 'cmp_photos',
			checks: 'chk_photos-website',
			maintenance: 'mnt_vega',
			users: 'usr_priya',
			toolcalls: 'tcl_2',
			repositories: 'repo_demo',
			'mcp-servers': 'mcp_storage',
			monitors: 'mon_photos-database',
			plugins: 'heating'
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

	it('links the failed restart to the versioned fix without changing a human runbook', async () => {
		const room = await get<Room>('/incidents/inc_141/room');
		expect(room.attempts?.[0]?.outcome).toBe("didn't help");
		expect(room.lesson).toContain('docker network connect');
		const path = '/components/cmp_internet';
		const detail = await get<ComponentDetail>(path);
		const book = detail.experience![0]!;
		const fix = book.lines[1]!;
		expect(fix.number).toBe(141);
		const edit = {
			version: book.version,
			lines: [{ was: fix.text, text: fix.text, pinned: true }],
			reason: 'Keep the verified command.'
		};
		expect((await send('PUT', path + '/experience', edit)).status).toBe(200);
		expect((await send('PUT', path + '/experience', edit)).status).toBe(409);
		const after = await get<ComponentDetail>(path);
		expect(after.experience![0]!.lines[0]?.pinned).toBe(true);
		expect(after.experience![1]).toEqual(book);
		expect(after.runbooks).toEqual(detail.runbooks);
	});

	it('finds a merged incident by number among resolved ones and follows its checks through a second merge', async () => {
		const past = await get<Incident[]>('/incidents?status=resolved&search=144');
		expect(past).toMatchObject([{ number: 144, mergedInto: { number: 142 } }]);
		const merge = (into: number, reason: string) => send('POST', '/incidents/inc_142/merge', { into, reason });
		expect((await merge(143, ' ')).status).toBe(422);
		expect((await merge(142, 'Same disk.')).status).toBe(409);
		expect((await merge(144, 'Same disk.')).status).toBe(409);
		expect((await merge(141, 'Same disk.')).status).toBe(409);
		const merged = await merge(143, 'Same disk.');
		expect(merged.status).toBe(200);
		expect(await merged.json()).toMatchObject({
			number: 143,
			severity: 'critical',
			mergedFrom: [{ number: 142 }, { number: 144 }]
		});
		const { world } = demo;
		expect(world.incident('144').mergedInto?.number).toBe(143);
		const check = () => world.find(world.db.checks, 'chk_photos-website');
		expect(check().incidentId).toBe('inc_143');
		const waiting = await get<Waiting>('/waiting');
		expect([...waiting.questions, ...waiting.approvals, ...waiting.pages].some((n) => n.incidentId === 'inc_142')).toBe(false);
		expect((await send('POST', '/incidents/inc_142/reopen', { body: 'Try again.' })).status).toBe(409);
		const separate = (id: string) => send('POST', `/incidents/${id}/separate`, { reason: 'Different disks.' });
		expect((await separate('inc_144')).status).toBe(409);
		expect((await separate('inc_142')).status).toBe(200);
		expect(world.incident('144').mergedInto?.number).toBe(142);
		expect(check().incidentId).toBe('inc_142');
		expect((await separate('inc_144')).status).toBe(200);
		expect(world.find(world.db.checks, 'chk_higherrorrate').incidentId).toBe('inc_144');
	});

	it('waits for an action and asks again on the remaining incident', async () => {
		const { world } = demo;
		const action = world.addCall('inc_142', world.system, 'docker_restart', null, {});
		const merge = () => send('POST', '/incidents/inc_142/merge', { into: 143, reason: 'Same disk.' });
		const busy = await merge();
		expect(busy.status).toBe(409);
		expect(await busy.text()).toContain("#142 is still busy with docker_restart. Merge them when that's done.");
		world.setCall(action.id, { status: 'succeeded' });
		await send('POST', '/incidents/inc_143/page', { text: 'Check the job.', urgent: true });
		const before = world.latestPage(world.incident('143'))!;
		expect(before.deliveries?.length).toBeGreaterThan(0);
		await send('POST', '/incidents/inc_142/page', { text: 'Check the disk.', urgent: true });
		expect((await merge()).status).toBe(200);
		const old = await send('POST', '/pages/pag_142/ack');
		expect(old.status).toBe(409);
		expect(await old.text()).toContain('Merged into #143. /app/incidents/143');
		const page = world.latestPage(world.incident('143'));
		expect(page?.id).not.toBe(before.id);
		expect((await send('POST', `/pages/${before.id}/ack`)).status).toBe(409);
		expect(page?.body).toContain('Check the job.');
		expect(page?.body).toContain('From #142 Photos is down: Check the disk.');
		expect(page?.ackedBy).toBeNull();
	});

	it('only mentions things that exist', () => {
		const { db } = demo.world;
		const everything = JSON.stringify(db);
		const known = new Set([...everything.matchAll(/"(?:id|targetId)":"([a-z]{3}_[^"]+)"/g)].map((match) => match[1]!));
		const mentioned = new Set(
			[
				...everything.matchAll(
					/"((?:mem|rbk|usr|cmp|grp|src|chk|inc|rsp|run|tcl|qst|pag|rot|esc|chn|pol|mnt|upd|mon)_[^"\\:]+)"/g
				)
			].map((match) => match[1]!)
		);
		expect([...mentioned].filter((id) => id !== 'run_command' && !known.has(id))).toEqual([]);
	});

	it('keeps both ends of links, rejects stale edits and retires replacements', async () => {
		const created = await send('POST', '/memories', {
			title: 'A smaller quota',
			body: 'Only 50 GB was available.',
			kind: 'fact',
			links: [{ relation: 'contradicts', targetId: 'mem_1' }]
		});
		expect(created.status).toBe(200);
		const { id, version, status } = await created.json();
		expect(status).toBe('confirmed');
		expect((await get<MemoryDetail>('/memories/mem_1')).links).toContainEqual({
			fromId: id,
			relation: 'contradicts',
			targetId: 'mem_1'
		});
		expect((await send('POST', '/memories/mem_1/confirm', { version: 1 })).status).toBe(200);
		expect((await send('PUT', '/memories/mem_1', { version: 1, title: 'Stale' })).status).toBe(409);
		expect(
			(
				await send('PUT', '/memories/' + id, {
					version,
					removeLinks: [{ relation: 'contradicts', targetId: 'mem_1' }],
					addLinks: [{ relation: 'supersedes', targetId: 'mem_1' }]
				})
			).status
		).toBe(200);
		expect(demo.world.db.memories.find((m) => m.id === 'mem_1')?.status).toBe('retired');
		expect((await send('POST', '/memories/' + id + '/retire', { version: 2 })).status).toBe(200);
		expect((await send('DELETE', '/memories/' + id + '?version=3')).ok).toBe(true);
		expect(demo.world.db.memoryLinks.some((l) => l.fromId === id)).toBe(false);
	});

	it('gives a repository a version, and refuses edits without one or with an old one', async () => {
		const path = '/repositories/repo_demo';
		const read = () => demo.fetch(new Request(url(path)));
		const put = (version: string, more: object = {}) =>
			demo.fetch(
				new Request(url(path), {
					method: 'PUT',
					headers: version ? { 'if-match': version } : {},
					body: JSON.stringify({
						name: 'deploy',
						branch: 'main',
						url: 'https://git.harbourlane.example/home/deploy.git',
						...more
					})
				})
			);
		const loaded = (await read()).headers.get('etag')!;
		expect((await put('')).status).toBe(422);
		const saved = await put(loaded, { hidden: ['private*'] });
		expect(saved.status).toBe(200);
		expect((await put(loaded, { description: 'Photos' })).status).toBe(409);
		expect(demo.world.db.repositories[0]!.hidden).toEqual(['private*']);
		const now = saved.headers.get('etag')!;
		expect(now).toBe((await read()).headers.get('etag'));

		const elsewhere = { url: 'https://code.example.com/app.git' };
		expect((await put(now, elsewhere)).status).toBe(422);
		expect((await put(now, { ...elsewhere, public: true, credential: { token: 'example' } })).status).toBe(422);
		expect((await put(now, { url: 'ssh://git@code.example.com/app.git', public: true })).status).toBe(422);
		const opened = await put(now, { ...elsewhere, public: true });
		expect((await put(opened.headers.get('etag')!, elsewhere)).status).toBe(422);
	});

	it('shows statuses that follow from its checks and incidents', () => {
		const before = demo.world.db.components.map((c) => [c.name, c.status]);
		demo.world.recompute();
		expect(demo.world.db.components.map((c) => [c.name, c.status])).toEqual(before);
	});

	it('refuses what a role may not do', async () => {
		demo.world.db.users[0] = { ...demo.world.db.users[0]!, role: 'viewer' };
		expect((await send('POST', '/incidents/inc_142/merge', { into: 143, reason: 'Same disk.' })).status).toBe(403);
		expect((await send('POST', '/incidents/inc_144/separate', { reason: 'Different disks.' })).status).toBe(403);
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
		expect(await get<Waiting>('/waiting')).toEqual({
			approvals: [
				expect.objectContaining({ tool: 'propose_change', incidentId: 'inc_143' }),
				expect.objectContaining({ tool: 'run_command', incidentId: 'inc_143' })
			],
			questions: [],
			pages: [],
			// These wait for nobody, and outlive what they came from.
			suggestions: [
				expect.objectContaining({ incidentNumber: 143, state: 'open' }),
				expect.objectContaining({ incidentNumber: 140, state: 'open' })
			]
		});
	});

	it('adds a suggested rule where it was shown, and lets it stand in for a person from then on', async () => {
		type List = { id: string; version: string; place: { position: number; above: { name: string }[] }; words: string }[];
		const [pool] = await get<List>('/suggested-rules');
		expect(pool!.words).toBe('Run “zpool status …” on atlas, up to 5 times per incident, without asking');
		const command = { tool: 'run_command', mode: 'assist', args: { runner: 'atlas', command: 'zpool status tank' } };
		const judged = async (body: object) => (await send('POST', '/policy/test', body)).json();
		expect(await judged(command)).toMatchObject({ effect: 'ask' });

		const path = `/suggested-rules/${pool!.id}/approve`;
		expect((await send('POST', path, { version: 'an older one' })).status).toBe(409);
		expect((await send('POST', path, { version: pool!.version })).status).toBe(200);
		const names = demo.world.db.policyRules.map((r) => r.name);
		expect(names[pool!.place.position]).toBe('Pool status');
		expect(names[pool!.place.position + 1]).toBe(pool!.place.above[0]!.name);
		expect(await judged(command)).toEqual({
			effect: 'allow',
			why: 'The rule “Pool status” allows run_command on atlas without asking.',
			ruleId: demo.world.db.policyRules[pool!.place.position]!.id
		});
		expect(await judged({ ...command, args: { ...command.args, container: 'app-web' } })).toMatchObject({ effect: 'ask' });
		expect(await judged({ ...command, args: { ...command.args, command: 'zpool destroy tank' } })).toMatchObject({
			effect: 'ask'
		});
		expect((await send('POST', path, { version: pool!.version })).status).toBe(409);
		expect(demo.world.db.audit[0]).toMatchObject({ action: 'rule.approve', objectName: 'Pool status' });
	});

	it('asks about what a host doesn’t list, unless a rule says exactly that', async () => {
		const judged = async (args: object, tool = 'read_file') =>
			(await send('POST', '/policy/test', { tool, mode: 'assist', args })).json();
		const [listed, other] = ['/srv/photos/compose.yaml', '/etc/exports'];
		expect(await judged({ runner: 'atlas', path: listed })).toMatchObject({ effect: 'allow', ruleId: 'pol_read' });
		expect(await judged({ runner: 'atlas', path: other })).toEqual({
			effect: 'ask',
			why: "/etc/exports isn't on this host's list, so a person has to approve reading it.",
			ruleId: 'pol_read'
		});
		expect(await judged({ runner: 'atlas', path: '/srv/../etc/exports' })).toMatchObject({ effect: 'ask' });
		expect(await judged({ runner: 'atlas', url: 'http://photos-web:3001/health' }, 'http_check')).toMatchObject({
			effect: 'allow'
		});
		expect(await judged({ runner: 'atlas', url: 'https://example.com' }, 'http_check')).toMatchObject({ effect: 'ask' });
		expect(await judged({ runner: 'atlas', container: 'gateway' }, 'docker_restart')).toMatchObject({ effect: 'ask' });
		// As the runner reads them: a name minds its case, a path is cleaned first, and the list of starts is free.
		expect(await judged({ runner: 'atlas', path: '/etc/../srv/photos//compose.yaml' })).toMatchObject({ effect: 'allow' });
		expect(await judged({ runner: 'atlas', unit: 'boots' }, 'journal')).toMatchObject({ effect: 'allow' });
		// A host without the key refuses by itself, so there's nobody to ask.
		expect(await judged({ runner: 'juno', path: other })).toMatchObject({ effect: 'allow' });

		const { db } = demo.world;
		const rule = (it: object) => ({
			...db.policyRules[0]!,
			classes: [],
			components: [],
			reason: '',
			effect: 'allow' as const,
			...it
		});
		const wide = rule({ id: 'pol_wide', name: 'Any file', tools: ['read_file'] });
		const exact = rule({
			id: 'pol_exact',
			name: 'Shares',
			tools: ['read_file'],
			runners: ['atlas'],
			args: { path: '/etc/exports' }
		});
		db.policyRules = [wide, ...db.policyRules];
		expect(await judged({ runner: 'atlas', path: other })).toMatchObject({ effect: 'ask', ruleId: 'pol_wide' });
		db.policyRules = [exact, ...db.policyRules];
		expect(await judged({ runner: 'atlas', path: other })).toEqual({
			effect: 'allow',
			why: 'The rule “Shares” allows read_file of /etc/exports on atlas without asking.',
			ruleId: 'pol_exact'
		});
	});

	it('gives a script its key once, when an admin says so', async () => {
		vi.useFakeTimers();
		const { id } = (await get<Waiting>('/waiting')).approvals.find((c) => c.tool === 'run_command')!;
		const [admin] = demo.world.db.users;
		demo.world.db.users[0] = { ...admin!, role: 'responder' };
		expect((await send('POST', `/toolcalls/${id}/decide`, { approve: true })).status).toBe(403);
		demo.world.db.users[0] = admin!;
		expect((await send('POST', `/toolcalls/${id}/decide`, { approve: true, grant: {} })).status).toBe(422);
		expect((await send('POST', `/toolcalls/${id}/decide`, { approve: true })).status).toBe(200);
		await vi.advanceTimersByTimeAsync(10_000);
		expect(demo.world.find(demo.world.db.toolCalls, id).status).toBe('succeeded');
		expect(demo.world.db.messages.at(-1)!.body).toContain('The lock is gone');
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

	it('takes a list of rules only from whoever has seen the one it has', async () => {
		const read = await demo.fetch(new Request(url('/policy/rules')));
		const tag = read.headers.get('etag')!;
		const rules = (await read.json()) as Record<string, unknown>[];
		const put = (list: object[]) =>
			demo.fetch(new Request(url('/policy/rules'), { method: 'PUT', headers: { 'if-match': tag }, body: JSON.stringify(list) }));
		const body = rules.map(({ ...rule }) => {
			for (const own of ['position', 'managed', 'createdAt', 'updatedAt']) delete rule[own];
			return Object.fromEntries(Object.entries(rule).filter(([, value]) => value !== null));
		});
		const saved = await put(body.slice(1));
		expect(saved.status).toBe(200);
		expect(saved.headers.get('etag')).not.toBe(tag);
		expect((await put(body)).status).toBe(409);
	});

	it('takes only one of two lists of rules that are sent at the same moment', async () => {
		const read = await demo.fetch(new Request(url('/check-rules')));
		const headers = { 'if-match': read.headers.get('etag')! };
		const put = (matchName: string) =>
			demo.fetch(new Request(url('/check-rules'), { method: 'PUT', headers, body: JSON.stringify([{ matchName }]) }));
		const both = await Promise.all([put('mine*'), put('theirs*')]);
		expect(both.map((r) => r.status).sort()).toEqual([200, 409]);
		const kept = both.find((r) => r.ok)!;
		const now = await demo.fetch(new Request(url('/check-rules')));
		expect(kept.headers.get('etag')).toBe(now.headers.get('etag'));
		expect(await kept.json()).toEqual(await now.json());
	});

	it('enrols a runner, unless its command was withdrawn before', async () => {
		fakeTime();
		const make = async (name: string) =>
			((await (await send('POST', '/runner-tokens', { name })).json()) as { token: { id: string } }).token.id;
		const enrolled = () => demo.world.db.runners.map((r) => r.name).filter((name) => name.startsWith('new-'));
		await make('new-kept');
		expect((await send('DELETE', `/runner-tokens/${await make('new-withdrawn')}`)).status).toBe(204);
		await vi.advanceTimersByTimeAsync(10_000);
		expect(enrolled()).toEqual(['new-kept']);
		expect(demo.world.db.runnerTokens.find((t) => t.name === 'new-kept')!.usedAt).not.toBeNull();
	});

	it('pages whoever the first step reaches that has somebody, and starts over when none does', async () => {
		const { db } = demo.world;
		const anyTime = { hours: [], disabled: false };
		db.users = db.users.map((u) => ({ ...u, ...anyTime }));
		const always = db.channels.find((c) => c.userId === 'usr_priya' && !c.urgentOnly)!;
		db.channels = [
			{ ...always, id: 'chn_tom', userId: 'usr_tom', urgentOnly: true, lastError: '' },
			{ ...always, id: 'chn_priya', enabled: true, lastError: '' }
		];
		const [policy] = db.escalation;
		const step = (id: string, waitMinutes: number) => ({ targets: [{ kind: 'user' as const, id }], waitMinutes });
		db.escalation = [{ ...policy!, isDefault: true, steps: [step('usr_tom', 5), step('usr_priya', 7)] }];
		const incident = (await (await send('POST', '/incidents', { title: 'Odd noise', severity: 'minor' })).json()) as {
			id: string;
		};
		type Page = (typeof db.pages)[number];
		const page = async (urgent: boolean) =>
			(await (await send('POST', `/incidents/${incident.id}/page`, { text: 'Look at this', urgent })).json()) as Page;
		const minutesLeft = (p: Page) => Math.round((Date.parse(p.nextAt!) - Date.now()) / 60_000);

		const first = await page(false);
		expect(first.deliveries!.map((d) => [d.userId, d.step, d.round])).toEqual([['usr_priya', 1, 0]]);
		expect([first.step, first.round, minutesLeft(first)]).toEqual([1, 0, 7]);

		const raised = await page(true);
		expect(raised.deliveries!.slice(1).map((d) => [d.userId, d.step, d.round])).toEqual([['usr_tom', 0, 1]]);
		expect([raised.step, raised.round, minutesLeft(raised)]).toEqual([0, 1, 5]);

		db.channels = [];
		demo.world.patch(db.pages, raised.id, { status: 'acked' });
		const unheard = await page(true);
		expect([unheard.deliveries, unheard.round, minutesLeft(unheard)]).toEqual([[], 1, 2]);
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

	it('gives the problems of an app report, those that are there first, and none of another kind', async () => {
		const list = await get<AppProblem[]>('/monitors/mon_photos-library/problems');
		expect(list.map((p) => p.text)).toEqual([
			'Storage for originals is almost full',
			"The map tiles can't be reached",
			'One import is waiting for a worker',
			'A duplicate was found in the library',
			'The faces database was rebuilding'
		]);
		expect(list.map((p) => p.overSince === null)).toEqual([true, true, true, false, false]);
		expect(list[0]).toMatchObject({ link: 'https://photos.harbourlane.example/admin/storage' });
		// Seen once, so it doesn't count as a check yet.
		expect(list[2]!.checkId).toBeNull();
		const checks = await get<Check[]>('/checks');
		const byId = new Map(checks.map((c) => [c.id, c]));
		expect(byId.get(list[0]!.checkId!)!).toMatchObject({ state: 'firing', muted: false, reportedImpact: 'degraded' });
		expect(byId.get(list[1]!.checkId!)!).toMatchObject({ state: 'firing', muted: true });
		expect(await get<AppProblem[]>('/monitors/mon_mail-sign-ins/problems')).toEqual([]);
		expect(await get<AppProblem[]>('/monitors/mon_films/problems')).toEqual([]);
		expect((await send('GET', '/monitors/mon_gone/problems')).status).toBe(404);
	});

	it('lets a viewer read the problems of an app report, but nobody below admin tries one', async () => {
		demo.world.db.users[0] = { ...demo.world.db.users[0]!, role: 'viewer' };
		expect((await send('GET', '/monitors/mon_photos-library/problems')).status).toBe(200);
		expect((await send('POST', '/monitors/try', { kind: 'app', config: {} })).status).toBe(403);
		demo.world.db.users[0] = { ...demo.world.db.users[0]!, role: 'responder' };
		expect((await send('GET', '/monitors/mon_photos-library/problems')).status).toBe(200);
		expect((await send('POST', '/monitors/try', { kind: 'app', config: {} })).status).toBe(403);
	});

	it('tries an app report with the settings the form would send', async () => {
		const tried = await send('POST', '/monitors/try', {
			kind: 'app',
			name: '',
			enabled: true,
			intervalSeconds: 600,
			timeoutSeconds: 30,
			failuresToFire: 2,
			config: {
				request: 'photos-status',
				read: { list: 'issues', text: ['message'], only: { severity: ['warning', 'error'] }, id: ['id'], link: 'wiki' }
			}
		});
		expect(tried.status).toBe(200);
		const body = await tried.json();
		expect(body).toEqual({
			latencyMs: expect.any(Number),
			report: {
				entries: 4,
				leftOut: 0,
				unread: 0,
				problems: [
					{ text: 'Storage for originals is almost full', link: 'https://photos.harbourlane.example/admin/storage' },
					{ text: "The map tiles can't be reached" },
					{ text: 'One import is waiting for a worker' }
				]
			}
		});
		// Whatever the read says, the answer is the one recorded for the request.
		const other = await send('POST', '/monitors/try', {
			kind: 'app',
			intervalSeconds: 600,
			timeoutSeconds: 30,
			config: { request: 'photos-status', read: { list: 'queues', text: ['message'] } }
		});
		expect(await other.json()).toEqual(body);
	});

	it('tries an app report under its own name, as the edit form does', async () => {
		// The server looks at no names when trying, so the demo must not refuse one that's in use.
		const tried = await send('POST', '/monitors/try', {
			kind: 'app',
			name: 'Photos library',
			enabled: true,
			intervalSeconds: 600,
			timeoutSeconds: 30,
			config: { request: 'photos-status', read: { list: 'issues', text: ['message'] } }
		});
		expect(tried.status).toBe(200);
		expect(await tried.json()).toMatchObject({ report: { entries: 4 } });
	});

	it('tries an app report and says when nothing is wrong and when nobody could ask', async () => {
		const none = await send('POST', '/monitors/try', {
			kind: 'app',
			intervalSeconds: 86_400,
			timeoutSeconds: 300,
			config: { request: 'mail-sign-ins', read: { list: 'results', text: ['error'], only: { ok: ['false'] }, id: ['id'] } }
		});
		expect(await none.json()).toMatchObject({ report: { entries: 4, problems: [], leftOut: 0, unread: 0 } });

		// A request whose runner is away can't be asked.
		demo.world.db.catalog.requests.find((r) => r.name === 'photos-status')!.runner = 'vega';
		const away = await send('POST', '/monitors/try', {
			kind: 'app',
			intervalSeconds: 600,
			timeoutSeconds: 30,
			config: { request: 'photos-status', read: { text: ['message'] } }
		});
		expect(await away.json()).toMatchObject({ notAsked: expect.stringContaining('vega'), report: null });
	});

	it('tries a request the demo has no answer for and says so', async () => {
		const refused = await send('POST', '/monitors/try', {
			kind: 'app',
			intervalSeconds: 600,
			timeoutSeconds: 30,
			config: { request: 'queue-length', read: { text: ['message'] } }
		});
		expect(await refused.json()).toMatchObject({ problem: 'it answered HTTP 404', report: null });
	});

	it('writes the try in the audit log, with the request it asked', async () => {
		await send('POST', '/monitors/try', {
			kind: 'app',
			intervalSeconds: 600,
			timeoutSeconds: 30,
			config: { request: 'photos-status', read: { text: ['message'] } }
		});
		expect(demo.world.db.audit[0]).toMatchObject({
			action: 'monitor.try',
			objectKind: 'monitor',
			objectName: '',
			data: { request: 'photos-status' }
		});
	});

	it('refuses to try an app report whose settings are wrong, on the field that is wrong', async () => {
		const tryWith = (config: object, extra: object = {}) =>
			send('POST', '/monitors/try', { kind: 'app', intervalSeconds: 600, timeoutSeconds: 30, config, ...extra });
		const field = async (pending: Promise<Response>) => {
			const response = await pending;
			expect(response.status).toBe(422);
			const body = (await response.json()) as { errors: { location: string; message: string }[] };
			return body.errors.map((e) => [e.location, e.message]);
		};
		expect(await field(tryWith({ read: { text: ['message'] } }))).toEqual([['body.config.request', 'is required']]);
		expect(await field(tryWith({ request: 'nope', read: { text: ['message'] } }))).toEqual([
			['body.config.request', "there's no request called nope"]
		]);
		expect(await field(tryWith({ request: 'photos-rebuild', read: { text: ['message'] } }))).toEqual([
			['body.config.request', 'the request photos-rebuild has the class write, and a monitor only reads']
		]);
		demo.world.db.catalog.requests.find((r) => r.name === 'queue-length')!.args = { days: { description: 'How far back' } };
		expect(await field(tryWith({ request: 'queue-length', read: { text: ['message'] } }))).toEqual([
			['body.config.request', "the request queue-length has arguments, and a monitor can't fill them in"]
		]);
		expect(await field(tryWith({ request: 'photos-status' }))).toEqual([['body.config.read.text', 'is required']]);
		expect(await field(tryWith({ request: 'photos-status', read: {} }))).toEqual([['body.config.read.text', 'is required']]);
		expect(await field(tryWith({ request: 'photos-status', read: { list: 'a..b', text: ['message'] } }))).toEqual([
			['body.config.read.list', 'the path "a..b" has an empty name']
		]);
		expect(await field(tryWith({ request: 'photos-status', read: { text: ['message'], id: [''] } }))).toEqual([
			['body.config.read.id', 'the id path is empty']
		]);
		expect(await field(tryWith({ request: 'photos-status', read: { text: ['message'] }, help: 'x'.repeat(2001) }))).toEqual([
			['body.config.help', 'at most 2000 characters']
		]);
		expect(await field(tryWith({ request: 'photos-status', read: { text: ['message'] }, expectStatus: ['abc'] }))).toEqual([
			['body.config.expectStatus', 'expected a status code or range such as 200-299']
		]);
		expect(await field(tryWith({ request: 'photos-status', read: { text: ['message'] } }, { intervalSeconds: 60 }))).toEqual([
			['body.intervalSeconds', 'must be between 300 and 2678400']
		]);
		expect(await field(tryWith({ request: 'photos-status', read: { text: ['message'] } }, { kind: 'http' }))).toEqual([
			['body.kind', "only an app report can be tried before it's saved"]
		]);
	});

	it('saves an app report and sends the same settings back when it is edited unchanged', async () => {
		const config = {
			request: 'photos-status',
			read: { list: 'issues', text: ['message'], only: { severity: ['warning', 'error'] }, id: ['id'], link: 'wiki' },
			help: 'Free space on atlas.',
			expectStatus: ['200-299', '400']
		};
		const created = await send('POST', '/monitors', {
			kind: 'app',
			name: 'Photos status tried',
			enabled: true,
			intervalSeconds: 600,
			timeoutSeconds: 30,
			failuresToFire: 2,
			config
		});
		expect(created.status).toBe(200);
		const { monitor } = (await created.json()) as { monitor: Monitor };
		expect(monitor).toMatchObject({ kind: 'app', config, intervalSeconds: 600, runnerId: null });
		// Editing it unchanged sends the same settings back.
		const saved = await send('PUT', `/monitors/${monitor.id}`, {
			kind: 'app',
			name: 'Photos status tried',
			enabled: true,
			intervalSeconds: 600,
			timeoutSeconds: 30,
			failuresToFire: 2,
			config
		});
		expect(saved.status).toBe(200);
		expect(((await saved.json()) as Monitor).config).toEqual(config);
		// A request that can't back a monitor is refused when saving too.
		const refused = await send('POST', '/monitors', {
			kind: 'app',
			name: 'Rebuild tried',
			intervalSeconds: 600,
			timeoutSeconds: 30,
			config: { request: 'photos-rebuild', read: { text: ['message'] } }
		});
		expect(refused.status).toBe(422);
	});
});
