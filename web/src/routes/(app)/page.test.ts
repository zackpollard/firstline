import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live, shared } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { needs } from '#lib/needs/needs.svelte.ts';
import { signInToDemo } from '../../test-helpers.ts';
import Overview from './+page.svelte';

describe('the overview', () => {
	let demo: Awaited<ReturnType<typeof signInToDemo>>;
	beforeEach(async () => {
		demo = await signInToDemo();
	});
	afterEach(() => {
		cleanup();
		live.stop();
		clearShared();
		demo.stop();
	});
	const failAll = () => {
		const { db } = demo.world;
		for (const page of db.pages.filter((p) => p.status === 'active')) {
			const failed = { status: 'failed' as const, error: 'could not reach the provider' };
			demo.world.patch(db.pages, page.id, { deliveries: page.deliveries!.map((d) => ({ ...d, ...failed })) });
		}
	};

	it('says where a recent incident was merged', async () => {
		render(Overview);
		const link = await screen.findByRole('link', { name: /Photos is slow.*Merged into #142/ });
		expect(link.getAttribute('href')).toBe('/app/incidents/144');
	});

	it('goes on at the headline after the last page that nobody heard was taken with the keyboard', async () => {
		failAll();
		render(Overview);
		const take = await screen.findByRole('button', { name: /^I've got it/ });
		expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Nobody has been told.');
		take.focus();
		take.click();
		await waitFor(() => expect(screen.queryByRole('button', { name: /^I've got it/ })).toBeNull());
		await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1 })));
	});

	it('keeps a question that can wait apart from what needs you, and for a week', async () => {
		const { db } = demo.world;
		const asked = { ...db.questions[0]!, incidentId: 'inc_141', options: [], quiet: true };
		db.pages = [];
		db.toolCalls = db.toolCalls.filter((c) => c.status !== 'pending_approval');
		db.questions = [
			{
				...asked,
				id: 'qst_old',
				body: 'What was it last month?',
				createdAt: new Date(Date.now() - 30 * 24 * 3600_000).toISOString()
			},
			{ ...asked, id: 'qst_new', body: 'What else did you change?', createdAt: new Date().toISOString() }
		];
		render(Overview);
		expect(await screen.findByRole('heading', { name: 'When you have time' })).toBeTruthy();
		expect(screen.getByText('What else did you change?')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Answer in #141' }).getAttribute('href')).toBe('/app/incidents/141#later');
		expect(screen.queryByText('What was it last month?')).toBeNull();
		expect(screen.queryByText(/needs? you:/)).toBeNull();
		expect(needs.count).toBe(0);
	});

	it('has suggested rules in one line for an admin, and counts them nowhere', async () => {
		render(Overview);
		const line = () => screen.queryByText(/^The responder suggests/);
		await waitFor(() => expect(line()?.textContent).toMatch(/^\s*The responder suggests 2 rules\./));
		expect(within(line()!).getByRole('link', { name: 'Look at them' }).getAttribute('href')).toBe('/app/responder/policy');
		expect(needs.count).toBe(5);

		demo.world.db.suggestions = demo.world.db.suggestions.filter((s) => s.id !== 'tcl_140_rule');
		demo.world.publish('toolcall.changed');
		await waitFor(() => expect(line()?.textContent).toContain('The responder suggests a rule: “Pool status”.'));
		expect(needs.count).toBe(5);

		demo.world.db.suggestions = demo.world.db.suggestions.map((s) => ({ ...s, client: 'Laptop agent' }));
		demo.world.publish('toolcall.changed');
		expect(await screen.findByText(/^“Laptop agent” suggests a rule: “Pool status”\./)).toBeTruthy();

		cleanup();
		live.stop();
		clearShared();
		demo.stop();
		demo = await signInToDemo('usr_tom');
		render(Overview);
		await screen.findByRole('heading', { name: /^Open incidents/ });
		await waitFor(() => expect(needs.sure).toBe(true));
		expect(line()).toBeNull();
	});

	it('leaves the focus alone when someone went on to something else meanwhile', async () => {
		failAll();
		render(Overview);
		(await screen.findByRole('button', { name: /^I've got it/ })).click();
		const elsewhere = screen.getByRole('link', { name: 'All incidents' });
		elsewhere.focus();
		await waitFor(() => expect(screen.queryByRole('button', { name: /^I've got it/ })).toBeNull());
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(document.activeElement).toBe(elsewhere);
	});

	it("says so when it can't tell any more whether a page reached anyone", async () => {
		failAll();
		render(Overview);
		await waitFor(() => expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Nobody has been told.'));
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', (request: Request) =>
			request.url.endsWith('/waiting') ? Promise.resolve(new Response('', { status: 500 })) : answer(request)
		);
		await shared.waiting.refresh();
		expect(await screen.findByText(/It didn't load whether the page about #142 reached anyone/)).toBeTruthy();
		expect(screen.getByRole('heading', { level: 1 }).textContent).not.toBe('Nobody has been told.');
	});
});
