import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared, shared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../test-helpers.ts';
import { needs, shortHeadline } from './needs.svelte.ts';
import NeedsTestPage from './NeedsTestPage.svelte';

describe('what needs you', () => {
	afterEach(() => {
		cleanup();
		live.stop();
		clearShared();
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
		expect(approval.textContent).toContain('storage__set_quota (write)');
		expect(approval.textContent).toContain('dataset: "tank/apps/photos-db"\nquota: "60G"');
		expect(approval.textContent).toContain("The responder's claim, not checked: The database needs room");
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

	it('says why an approval was refused, and takes it off the list when someone else decided', async () => {
		const demo = await signInToDemo('usr_tom');
		render(NeedsTestPage);
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		const { db } = demo.world;
		const rules = db.policyRules;
		db.policyRules = rules.map((r) => (r.id === 'pol_write' ? { ...r, effect: 'deny' as const } : r));
		within(approval).getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(approval.textContent).toContain("can't go ahead because policy doesn't allow it any more"));
		expect(approval.textContent).toContain("Your answer wasn't taken");
		expect(approval.textContent).not.toContain('How it is now');

		db.policyRules = rules;
		const { id } = db.toolCalls.find((c) => c.status === 'pending_approval')!;
		db.toolCalls = db.toolCalls.map((c) => (c.id === id ? { ...c, status: 'approved' as const, decidedBy: 'usr_priya' } : c));
		within(approval).getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(screen.queryByRole('article', { name: 'Approve storage__set_quota' })).toBeNull());
		await waitFor(() => expect(toast.list.map((t) => t.text)).toContain('Priya Raman already approved this call.'));
		demo.stop();
	});

	it("doesn't claim that nothing ran when someone else approved it and the list is out of date", async () => {
		const demo = await signInToDemo('usr_tom');
		render(NeedsTestPage);
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', (request: Request) =>
			request.url.endsWith('/waiting') ? Promise.resolve(new Response('', { status: 502 })) : answer(request)
		);
		const { db } = demo.world;
		db.toolCalls = db.toolCalls.map((c) =>
			c.status === 'pending_approval' ? { ...c, status: 'running' as const, decidedBy: 'usr_priya' } : c
		);
		within(approval).getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(approval.textContent).toContain('Priya Raman already approved this call.'));
		expect(approval.textContent).toMatch(/How it is now:\s*Running/);
		expect(approval.textContent).not.toContain('Nothing ran');
		expect(
			within(approval)
				.getByRole('button', { name: /^Approve/ })
				.getAttribute('aria-disabled')
		).toBe('true');
		demo.stop();
	});

	it("says that it's approved, not that it runs", async () => {
		const demo = await signInToDemo('usr_tom');
		toast.list = [];
		render(NeedsTestPage);
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		within(approval).getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(toast.list).toHaveLength(1));
		expect(toast.list[0]!.text).toBe("Approved. The incident's story will say how storage__set_quota went.");
		demo.stop();
	});

	it("doesn't say that a page is dealt with while one of its approvals still waits", async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const page = db.pages[0]!;
		const approval = page.reasons.find((reason) => reason.kind === 'approval')!;
		const decided = { ...approval, refId: 'tcl_decided', at: page.createdAt };
		demo.world.patch(db.pages, page.id, { reasons: [decided, approval] });
		db.questions = [];
		render(NeedsTestPage);
		needs.open = true;
		const call = await screen.findByRole('article', { name: /^Page:/ });
		await waitFor(() => expect(call.textContent).toContain('An approval, dealt with already'));
		expect(call.textContent).not.toContain('Nothing in it is left to do');
		demo.stop();
	});

	it('says which pages it knows nothing about, and goes on warning about the others', async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const page = db.pages[0]!;
		const failed = { status: 'failed' as const, error: 'could not reach the provider' };
		demo.world.patch(db.pages, page.id, { deliveries: page.deliveries!.map((d) => ({ ...d, ...failed })) });
		const other = db.incidents.find((i) => i.id !== page.incidentId && i.status !== 'resolved')!;
		db.pages.push({ ...page, id: 'pag_other', title: 'The other', incidentId: other.id, deliveries: [] });
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', (request: Request) =>
			request.url.includes(`/incidents/${other.id}/room`) ? Promise.resolve(new Response('', { status: 500 })) : answer(request)
		);
		render(NeedsTestPage);
		needs.open = true;
		const known = await screen.findByRole('article', { name: `Page: ${page.title}` });
		await waitFor(() => expect(known.textContent).toContain('Nobody has been told.'));
		const unknown = screen.getByRole('article', { name: 'Page: The other' });
		expect(unknown.textContent).toContain("It didn't load whether this reached anyone.");
		expect(unknown.textContent).not.toContain('Nobody has been told.');
		demo.stop();
	});

	it("doesn't go on saying that nobody was told once finding out fails", async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const page = db.pages[0]!;
		const failed = { status: 'failed' as const, error: 'could not reach the provider' };
		demo.world.patch(db.pages, page.id, { deliveries: page.deliveries!.map((d) => ({ ...d, ...failed })) });
		render(NeedsTestPage);
		needs.open = true;
		const call = await screen.findByRole('article', { name: /^Page:/ });
		await waitFor(() => expect(call.textContent).toContain('Nobody has been told.'));
		vi.stubGlobal('fetch', () => Promise.resolve(new Response('', { status: 502 })));
		await shared.deliveries.refresh();
		await waitFor(() => expect(call.textContent).toContain("It didn't load whether this reached anyone."));
		expect(call.textContent).not.toContain('Nobody has been told.');
		demo.stop();
	});

	it('says on the page itself that it reached nobody', async () => {
		const demo = await signInToDemo();
		const failed = { status: 'failed' as const, error: 'could not reach the provider' };
		const page = demo.world.db.pages[0]!;
		demo.world.patch(demo.world.db.pages, page.id, { deliveries: page.deliveries!.map((d) => ({ ...d, ...failed })) });
		render(NeedsTestPage);
		needs.open = true;
		const call = await screen.findByRole('article', { name: /^Page:/ });
		await waitFor(() => expect(call.textContent).toContain('Nobody has been told.'));
		expect(call.textContent).toContain('could not reach the provider');
		demo.stop();
	});

	it("doesn't ask again for what was answered while the page goes on", async () => {
		const demo = await signInToDemo();
		const page = demo.world.db.pages[0]!;
		demo.world.patch(demo.world.db.pages, page.id, { reasons: page.reasons.filter((reason) => reason.refId) });
		demo.world.db.toolCalls = demo.world.db.toolCalls.filter((c) => c.status !== 'pending_approval');
		demo.world.db.questions = [];
		render(NeedsTestPage);
		needs.open = true;
		const call = await screen.findByRole('article', { name: /^Page:/ });
		await waitFor(() => expect(call.textContent).toContain('An approval, dealt with already: storage__set_quota (write)'));
		expect(call.textContent).not.toContain('quota: "60G"');
		expect(call.textContent).toContain('Nothing in it is left to do');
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
