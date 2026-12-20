import { cleanup, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live, shared } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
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
