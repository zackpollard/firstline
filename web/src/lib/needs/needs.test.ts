import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared, shared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../test-helpers.ts';
import { headline, needs, shortHeadline } from './needs.svelte.ts';
import NeedsTestPage from './NeedsTestPage.svelte';

/** Outside of a component, nothing asks for the names of the hosts. */
const headlines = async () => {
	await shared.runners.refresh();
	return needs.groups.map(headline);
};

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
		await waitFor(() => expect(document.title).toBe('(5) Overview · Firstline'));
		(
			await screen.findByRole('button', { name: /Acknowledge the page, approve storage__set_quota and answer a question/ })
		).click();

		const approval = await screen.findByRole('article', { name: 'Approve storage__set_quota' });
		expect(screen.getByRole('link', { name: 'Review the proposed change' }).getAttribute('href')).toContain('#change-');
		expect(screen.queryByRole('article', { name: 'Approve propose_change' })).toBeNull();
		expect(approval.textContent).toContain('Set quota through storage');
		expect(approval.textContent).toContain('storage__set_quota (write)');
		expect(approval.textContent).toContain('dataset: "tank/apps/photos-db"\nquota: "60G"');
		expect(approval.textContent).toContain("The responder's claim, not checked: The database needs room");

		within(approval).getByRole('button', { name: 'Reject' }).click();
		await within(approval).findByRole('textbox', { name: /Tell the responder why/ });
		expect(approval.textContent).not.toContain('rejected key');
	});

	it('says less where there is less room', async () => {
		await signInToDemo();
		render(NeedsTestPage);
		await waitFor(() => expect(needs.groups).toHaveLength(2));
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
		expect(document.title).toBe('(3) Overview · Firstline');
		demo.stop();
	});

	it('says which key a script gets for one run, and lets an admin approve it once', async () => {
		const demo = await signInToDemo();
		render(NeedsTestPage);
		await waitFor(async () => expect(await headlines()).toContain('Review a proposed change and approve run_command on atlas'));
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve run_command' });
		expect(approval.textContent).toContain('Run a script on atlas with a secret for this one run');
		expect(approval.textContent).toContain("For this one run only, the script gets what isn't allowed on atlas otherwise:");
		expect(approval.textContent).toContain('PASSWORD on atlas is the key "BACKUP_PASSWORD" from the store keys');
		expect(approval.textContent).not.toContain('You can reject it');
		expect(within(approval).queryByRole('checkbox')).toBeNull();
		within(approval).getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(screen.queryByRole('article', { name: 'Approve run_command' })).toBeNull());
		expect(demo.world.db.toolCalls.find((c) => c.tool === 'run_command')?.decidedBy).toBe('usr_priya');
		expect(demo.world.db.grants).toEqual([]);
		demo.stop();
	});

	it('leaves the yes to a key for one run to an admin, and the no to everybody who responds', async () => {
		const demo = await signInToDemo('usr_tom');
		render(NeedsTestPage);
		await waitFor(async () => expect(await headlines()).toContain('Get an admin to approve run_command on atlas'));
		const [first, second] = needs.groups;
		expect(shortHeadline({ ...first!, needs: [...second!.needs, ...first!.needs.slice(0, 1)] })).toBe(
			'Get an admin and acknowledge'
		);
		needs.open = true;
		const approval = await screen.findByRole('article', { name: 'Approve run_command' });
		expect(approval.textContent).toContain('Only an admin can approve this. You can reject it.');
		const approve = within(approval).getByRole('button', { name: /^Approve/ });
		expect(approve.getAttribute('aria-disabled')).toBe('true');
		approve.click();
		within(approval).getByRole('button', { name: 'Reject' }).click();
		expect(
			(await within(approval).findByRole('textbox', { name: /Tell the responder why/ })).getAttribute('aria-describedby')
		).toBe(within(approval).getByText(/^It can't ask for a rejected key again in this incident, even if you say so here\./).id);
		within(approval).getByRole('button', { name: 'Reject it' }).click();
		await waitFor(() => expect(screen.queryByRole('article', { name: 'Approve run_command' })).toBeNull());
		expect(demo.world.db.toolCalls.find((c) => c.tool === 'run_command')).toMatchObject({
			status: 'rejected',
			decidedBy: 'usr_tom'
		});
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

	it('says when a question waits to see whether a fix worked', async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const [question] = db.questions;
		render(NeedsTestPage);
		needs.open = true;
		const asks = await screen.findByRole('article', { name: 'Question from the responder' });
		expect(asks.textContent).not.toContain('Nobody is paged');
		demo.world.patch(db.questions, question!.id, { pageAt: '2026-12-22T21:06:00Z' });
		await shared.waiting.refresh();
		await waitFor(() =>
			expect(asks.textContent).toContain('Nobody is paged for it before 21:06, and not at all if every check has recovered')
		);
		demo.stop();
	});

	it('knows how the messages went without asking for the rooms', async () => {
		const demo = await signInToDemo();
		const answer = globalThis.fetch;
		const asked: string[] = [];
		vi.stubGlobal('fetch', (request: Request) => {
			asked.push(new URL(request.url).pathname);
			return answer(request);
		});
		const page = demo.world.db.pages[0]!;
		demo.world.patch(demo.world.db.pages, page.id, { createdAt: '2026-12-01T00:00:00Z', deliveries: [] });
		demo.world.db.incidents = demo.world.db.incidents.map((i) => ({ ...i, activeSince: '2026-12-01T00:00:00Z' }));
		render(NeedsTestPage);
		needs.open = true;
		const call = await screen.findByRole('article', { name: `Page: ${page.title}` });
		await waitFor(() => expect(call.textContent).toContain('has nobody to go to'));
		expect(asked).toContain('/api/v1/waiting');
		expect(asked.filter((path) => path.endsWith('/room'))).toEqual([]);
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
		await shared.waiting.refresh();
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

	it('leaves a page out once everything it asked for is settled, and says so in the story', async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const page = db.pages[0]!;
		demo.world.patch(db.pages, page.id, { reasons: page.reasons.filter((reason) => reason.refId) });
		render(NeedsTestPage);
		needs.open = true;
		await screen.findByRole('article', { name: /^Page:/ });
		for (const call of db.toolCalls.filter((c) => c.status === 'pending_approval'))
			demo.world.setCall(call.id, { status: 'rejected' });
		db.questions = [];
		demo.world.tick();
		await waitFor(() => expect(screen.queryByRole('article', { name: /^Page:/ })).toBeNull());
		expect(db.timeline.at(-1)).toMatchObject({ kind: 'page', title: 'Page cancelled' });
		demo.stop();
	});

	it('offers to stop the paging even when an approval is all it is about', async () => {
		const demo = await signInToDemo();
		const page = demo.world.db.pages[0]!;
		demo.world.patch(demo.world.db.pages, page.id, { reasons: page.reasons.filter((reason) => reason.refId) });
		render(NeedsTestPage);
		await waitFor(() => expect(needs.count).toBe(4));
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
