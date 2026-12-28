import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeAll, expect, it, onTestFinished, vi } from 'vitest';
import type { ToolSpec } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { needs } from '#lib/needs/needs.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import RoomTest from './RoomTest.svelte';

// jsdom lays nothing out, so it has neither of these.
beforeAll(() => {
	const nothing = class {
		observe() {}
		unobserve() {}
		disconnect() {}
	};
	vi.stubGlobal('IntersectionObserver', nothing);
	vi.stubGlobal('ResizeObserver', nothing);
	Element.prototype.scrollTo ??= () => {};
});

let demo: Awaited<ReturnType<typeof signInToDemo>>;
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	document.body.innerHTML = '';
});
async function enter(number: string, user?: string, before?: () => void) {
	demo = await signInToDemo(user);
	toast.list = [];
	before?.();
	render(RoomTest, { number });
	await screen.findByRole('log');
}
const later = () => screen.findByRole('region', { name: 'When you have time' });
const story = () => screen.getByRole('log').textContent.replace(/\s+/g, ' ');

it('has a suggested rule under what can wait, and never among what needs somebody', async () => {
	await enter('143');
	const section = await later();
	expect(await within(section).findByRole('article', { name: /^Run “zpool status …” on atlas/ })).toBeTruthy();
	expect(section.closest('#later')).toBeTruthy();
	const before = needs.count;
	expect(document.getElementById('needs')!.textContent).not.toContain('Pool status');

	demo.world.db.suggestions = demo.world.db.suggestions.filter((s) => s.incidentId !== 'inc_143');
	demo.world.publish('toolcall.changed', 'inc_143', 'tcl_143_rule');
	await waitFor(() => expect(screen.queryByRole('region', { name: 'When you have time' })).toBeNull(), { timeout: 3_000 });
	expect(needs.count).toBe(before);
});

it('can answer one after the incident is over, and goes on at the heading', async () => {
	await enter('140');
	const section = await later();
	const approve = await within(section).findByRole('button', { name: 'Approve rule' });
	approve.focus();
	approve.click();
	await waitFor(() => expect(toast.list.map((t) => t.text)).toEqual(['“Health checks in deploy” added as rule 7.']));
	await waitFor(() => expect(screen.queryByRole('button', { name: 'Approve rule' })).toBeNull());
	expect(demo.world.db.policyRules[6]!.name).toBe('Health checks in deploy');
	await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1 })));
	// Nothing is left to do, but what came of it stays with the incident.
	expect(await screen.findByRole('region', { name: 'Suggested rules' })).toBeTruthy();
	expect(screen.getByText(/^Priya Raman approved it on/)).toBeTruthy();
});

it('tells about a suggestion once, with the way to it while somebody can answer', async () => {
	await enter('143');
	await waitFor(() => expect(story()).toContain('Suggested a rule: Pool status by the responder'));
	expect(story()).not.toContain('Suggest a rule'); // the call itself
	expect(screen.getByRole('link', { name: 'Look at it when you have time' }).getAttribute('href')).toBe('#later');
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	await enter('139');
	await waitFor(() => expect(story()).toContain('Approved the rule “Back onto the edge network”'));
	expect(screen.queryByRole('link', { name: 'Look at it when you have time' })).toBeNull();
});

it('names another agent that suggested one', async () => {
	await enter('138');
	await waitFor(() => expect(story()).toContain('Suggested a rule: Anything of Recipes by “Laptop agent”'));
	const section = await screen.findByRole('region', { name: 'Suggested rules' });
	within(section).getByText('Anything of Recipes').click();
	expect(await within(section).findAllByText('“Laptop agent” says:')).toHaveLength(3);
	expect(section.textContent.replace(/\s+/g, ' ')).toContain('Suggested by the connected agent “Laptop agent”');
	expect(section.textContent).not.toContain('The responder says');
});

it('shows an incident as an older server sends it, which knows no suggestions', async () => {
	const answer = globalThis.fetch;
	onTestFinished(() => void vi.stubGlobal('fetch', answer));
	await enter('143', undefined, () => {
		const now = globalThis.fetch;
		vi.stubGlobal('fetch', async (request: Request) => {
			const response = await now(request);
			if (!/\/(room|waiting)$/.test(request.url)) return response;
			const { suggestions: _, ...older } = (await response.json()) as Record<string, unknown>;
			return Response.json(older);
		});
	});
	// It has approvals that wait, and they can be answered.
	expect(await screen.findByRole('article', { name: /^Approve run_command/ })).toBeTruthy();
	expect(story()).toContain('Suggested a rule: Pool status');
	expect(screen.queryByRole('region', { name: 'When you have time' })).toBeNull();
});

it('says which rule let a command run', async () => {
	await enter('140');
	const line = await screen.findByText('Allowed by the rule “Back onto the edge network”');
	expect(line.closest('button')!.textContent).toContain('docker_network_connect');
	expect(screen.getAllByText(/^Allowed by the rule/)).toHaveLength(1);
});

it('says which rule let a change through instead of who approved it', async () => {
	await enter('140', undefined, () => {
		const { db } = demo.world;
		const proposal = db.proposals.find((p) => p.title === 'Use the new Music health check')!;
		delete proposal.approvedBy;
		db.toolCalls = db.toolCalls.map((c) =>
			c.id === proposal.id
				? {
						...c,
						...{ decision: 'allow', decidedBy: '', decidedAt: null },
						decisionWhy: 'The rule “Health checks” allows propose_change of deploy without asking.'
					}
				: c
		);
	});
	const change = await screen.findByRole('article', { name: 'Use the new Music health check' });
	expect(within(change).getByText('Allowed by the rule “Health checks”')).toBeTruthy();
	expect(within(change).queryByText(/^Approved by/)).toBeNull();
	const other = screen.getByRole('article', { name: 'Restore the previous Music health check' });
	expect(await within(other).findByText('Approved by Priya Raman')).toBeTruthy();
});

it('doesn’t offer people to suggest a rule', async () => {
	await enter('142');
	const answer = globalThis.fetch;
	onTestFinished(() => void vi.stubGlobal('fetch', answer));
	vi.stubGlobal('fetch', async (request: Request) => {
		const response = await answer(request);
		if (!request.url.endsWith('/tools')) return response;
		const suggest: ToolSpec = { name: 'suggest_rule', class: 'platform', description: 'Suggest a rule.', schema: {} };
		return Response.json([...((await response.json()) as ToolSpec[]), suggest]);
	});
	(await screen.findByRole('button', { name: 'Run a tool' })).click();
	const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
	const field = await dialog.findByLabelText('Tool');
	field.focus();
	field.click();
	expect((await screen.findAllByRole('option', { name: /docker_/ })).length).toBeGreaterThan(0);
	expect(screen.queryByRole('option', { name: /suggest_rule/ })).toBeNull();
});
