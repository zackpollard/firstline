import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import ChannelList from '#lib/people/ChannelList.svelte';
import { signInToDemo } from '../../test-helpers.ts';
import Overview from './+page.svelte';
import Responder from './responder/+page.svelte';
import Publishing from './settings/publishing/+page.svelte';
import Secrets from './settings/secrets/+page.svelte';
import Sources from './signals/+page.svelte';

/** What another version stored, or a provider left behind that somebody removed. */
describe('an integration that this version does not have', () => {
	let demo: Awaited<ReturnType<typeof signInToDemo>>;
	const sent: { method: string; body: unknown }[] = [];
	beforeEach(async () => {
		demo = await signInToDemo();
		sent.length = 0;
	});
	afterEach(() => {
		cleanup();
		live.stop();
		clearShared();
		demo.stop();
	});
	/** Its name is no kind that the types know. */
	const gone = 'gone' as never;
	async function menu(name: string, item: string) {
		(await screen.findByRole('button', { name })).dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
		return screen.findByRole('menuitem', { name: item });
	}
	const off = (element: HTMLElement) => element.hasAttribute('data-disabled') || element.getAttribute('aria-disabled') === 'true';

	it('is named among the sources, which can still be removed', async () => {
		const { db } = demo.world;
		db.sources = [
			...db.sources,
			{ ...db.sources.find((s) => s.kind === 'kuma')!, id: 'src_gone', name: 'Old watcher', kind: gone }
		];
		render(Sources);
		const row = (await screen.findByText('Old watcher')).closest('tr')!;
		expect(row.textContent).toContain('This version of Firstline has no kind of source called “gone”.');
		expect(row.textContent).not.toContain('undefined');
		expect(
			off(await menu('More for Old watcher', 'How to set it up This version of Firstline has no kind of source called “gone”.'))
		).toBe(true);
		expect(off(await screen.findByRole('menuitem', { name: 'Delete' }))).toBe(false);
	});

	it("is named among someone's channels, and doesn't count as a way to reach them", async () => {
		const { db } = demo.world;
		const mine = db.channels.find((c) => c.userId === 'usr_priya')!;
		db.channels = [{ ...mine, id: 'chn_gone', name: 'Old pager', kind: gone, enabled: true, lastError: '' }];
		render(ChannelList, { userId: 'usr_priya' });
		const row = (await screen.findByText('Old pager')).closest('li')!;
		expect(row.textContent).toContain('This version of Firstline has no kind of channel called “gone”.');
		expect(screen.getByText(/^Every channel failed/)).toBeTruthy();
		expect(within(row).queryByRole('switch')).toBeNull();
		expect(off(within(row).getByRole('button', { name: /Send a test/ }))).toBe(true);
		expect(off(await menu('More for Old pager', 'Delete'))).toBe(false);
	});

	it('is named among the places to publish to, and keeps its settings when another one changes', async () => {
		const { db } = demo.world;
		const old = { id: 'old', kind: gone, bucket: 'attic', repository: 'team/old', secretName: 'old_key', enabled: true };
		const local = { id: 'local', kind: 'directory' as const, path: '/srv/status', enabled: true };
		db.settings.publish.targets = [old, local];
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', async (request: Request) => {
			if (request.method === 'PUT') sent.push({ method: request.method, body: await request.clone().json() });
			return answer(request);
		});
		render(Publishing);
		const row = (await screen.findByText('old')).closest('li')!;
		expect(row.textContent).toContain('This version of Firstline has no kind of place to publish to called “gone”.');
		(await screen.findByRole('switch', { name: 'Publish to local' })).click();
		await waitFor(() => expect(sent).toHaveLength(1));
		expect(sent[0]!.body).toMatchObject({ targets: [old, { ...local, enabled: false }] });
		cleanup();

		render(Secrets);
		expect(await screen.findByText(/old_key isn't stored/)).toBeTruthy();
	});

	it('is named among the secret stores, which can still be removed', async () => {
		demo.world.db.catalog.secretStores = [{ name: 'old-keys', kind: gone, config: { path: 'jobs' } }];
		render(Secrets);
		const row = (await screen.findByText('old-keys')).closest<HTMLElement>('.row')!;
		expect(row.textContent).toContain('This version of Firstline has no kind of secret store called “gone”.');
		expect(row.textContent).not.toContain('undefined');
		expect(off(within(row).getByRole('button', { name: /^Test login/ }))).toBe(true);
		expect(off(within(row).getByRole('button', { name: /^Edit/ }))).toBe(true);
		expect(off(within(row).getByRole('button', { name: /^Remove/ }))).toBe(false);
	});

	it('is named as the engine, and another one can be chosen', async () => {
		demo.world.db.settings.responder.engine = gone;
		render(Responder);
		expect(await screen.findByText(/has no engine called “gone”/)).toBeTruthy();
		expect(screen.getByRole('radio', { name: /^Claude Code/ })).toBeTruthy();
	});

	it('is named on the overview', async () => {
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', async (request: Request) => {
			const response = await answer(request);
			if (!request.url.endsWith('/overview')) return response;
			return Response.json({ ...(await response.json()), providerProblem: 'Source "Old watcher": no such thing' });
		});
		render(Overview);
		expect(await screen.findByText('Source "Old watcher": no such thing')).toBeTruthy();
	});
});

describe('installing an engine', () => {
	it('installs the one that is chosen', async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		db.settings.responder.engine = 'claude-code';
		db.responder.engines = db.responder.engines.map((e) => (e.name === 'claude-code' ? { ...e, installed: false } : e));
		const asked: string[] = [];
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', (request: Request) => {
			if (request.method === 'POST') asked.push(new URL(request.url).pathname);
			return answer(request);
		});
		render(Responder);
		await fireEvent.click(await screen.findByRole('button', { name: 'Install Claude Code' }));
		await waitFor(() => expect(asked).toEqual(['/api/v1/responder/claude-code/install']));
		cleanup();
		live.stop();
		clearShared();
		demo.stop();
	});
});
