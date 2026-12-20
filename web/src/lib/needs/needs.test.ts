import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { signInToDemo } from '../../test-helpers.ts';
import { needs, shortHeadline } from './needs.svelte.ts';
import NeedsTestPage from './NeedsTestPage.svelte';

describe('what needs you', () => {
	afterEach(() => {
		cleanup();
		live.stop();
		needs.open = false;
	});

	it('counts in the tab title, and shows the exact action to approve', async () => {
		await signInToDemo();
		render(NeedsTestPage);
		await waitFor(() => expect(document.title).toBe('(3) Overview · Firstline'));
		(
			await screen.findByRole('button', { name: /Acknowledge the page, approve storage__set_quota and answer a question/ })
		).click();

		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		expect(approval.textContent).toContain('"tank/apps/photos-db"');
		expect(approval.textContent).toContain('Its reason, in its own words');
	});

	it('says less where there is less room', async () => {
		await signInToDemo();
		render(NeedsTestPage);
		await waitFor(() => expect(needs.groups).toHaveLength(1));
		const [group] = needs.groups;
		expect(shortHeadline(group!)).toBe('Acknowledge, approve and answer');
		expect(shortHeadline({ ...group!, needs: group!.needs.slice(1, 2) })).toBe('Approve storage__set_quota');
	});

	it('approves with a grant for exactly that call, and the list shrinks', async () => {
		const demo = await signInToDemo('usr_tom');
		render(NeedsTestPage);
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		within(approval).getByRole('checkbox').click();
		within(approval).getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(screen.queryByRole('article', { name: 'Approve storage__set_quota' })).toBeNull());
		expect(demo.world.db.grants[0]?.args).toEqual({ dataset: 'tank/apps/photos-db', quota: '60G' });
		expect(document.title).toBe('(2) Overview · Firstline');
		demo.stop();
	});

	it('offers to stop the paging even when an approval is all it is about', async () => {
		const demo = await signInToDemo();
		const page = demo.world.db.pages[0]!;
		demo.world.patch(demo.world.db.pages, page.id, { reasons: page.reasons.filter((reason) => reason.refId) });
		render(NeedsTestPage);
		await waitFor(() => expect(needs.count).toBe(2));
		needs.open = true;
		(await screen.findByRole('button', { name: "I've got it" })).click();
		await waitFor(() => expect(demo.world.db.pages[0]!.status).toBe('acked'));
		expect(await screen.findByRole('article', { name: 'Approve storage__set_quota' })).toBeTruthy();
	});

	it("doesn't say that nothing is waiting when it couldn't find out", async () => {
		await signInToDemo();
		vi.stubGlobal('fetch', () => Promise.resolve(new Response('', { status: 502 })));
		render(NeedsTestPage);
		expect(await screen.findByText('Something may need you.')).toBeTruthy();
		expect(needs.sure).toBe(false);
		expect(screen.queryByText('Nothing needs you')).toBeNull();
	});

	it('tells viewers that others are needed, not them', async () => {
		await signInToDemo('usr_mette');
		render(NeedsTestPage);
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		expect(document.title).toBe('Overview · Firstline');
		expect(
			within(approval)
				.getByRole('button', { name: /^Approve/ })
				.getAttribute('aria-disabled')
		).toBe('true');
		expect(screen.getByRole('dialog', { name: 'Waiting for a responder' })).toBeTruthy();
	});
});
