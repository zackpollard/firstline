import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeAll, expect, it, onTestFinished, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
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
	before?.();
	render(RoomTest, { number });
	await screen.findByRole('log');
}
/** A question that waits for an answer after everything recovered. */
const ask = (incidentId: string) =>
	demo.world.db.questions.push({
		...demo.world.db.questions[0]!,
		id: `qst_${incidentId}`,
		incidentId,
		body: 'What else did you change?',
		options: [],
		quiet: true
	});

it("corrects an outcome, and puts the old one back when that isn't saved", async () => {
	await enter('141');
	const outcome = await screen.findByLabelText<HTMLSelectElement>('Correct outcome of Restart gateway · approved');
	expect(outcome.value).toBe("didn't help");
	await fireEvent.change(outcome, { target: { value: 'unclear' } });
	expect(await screen.findByText('Corrected by a person')).toBeTruthy();
	expect(demo.world.db.attempt.outcome).toBe('unclear');

	demo.world.db.attempt.callId = 'tcl_gone';
	await fireEvent.change(outcome, { target: { value: 'helped' } });
	expect(await screen.findByText('No attempt for this call.', { selector: '[role=alert]' })).toBeTruthy();
	expect(outcome.value).toBe('unclear');
	expect(demo.world.db.attempt.outcome).toBe('unclear');
});

it('shows a script line by line, with nothing hidden in it', async () => {
	await enter('141', undefined, () => {
		demo.world.db.attempt.action = 'run_command inside photos-app on atlas (with the secret metrics-key)';
		demo.world.db.attempt.script = 'rm -f /tmp/app.lock\necho \u202edone';
	});
	expect(await screen.findByText(/^run_command inside photos-app on atlas/)).toBeTruthy();
	expect(screen.getByRole('region', { name: 'Script' }).textContent).toBe('rm -f /tmp/app.lock\necho \\u{202e}done');
});

it('shows a viewer the outcome without a way to correct it', async () => {
	await enter('141', 'usr_mette');
	expect(await screen.findByText('Checks did not clear within ten minutes.')).toBeTruthy();
	expect(screen.queryByLabelText(/^Correct outcome/)).toBeNull();
});

it('shows what the review learned in a room that is already open', async () => {
	await enter('141');
	const said = await screen.findByText(/^The gateway was missing its network\. A person restored it/);
	const room = await demo.fetch(new Request('http://localhost/api/v1/incidents/inc_141/room'));
	const { lesson } = (await room.json()) as { lesson: string };
	expect(said.textContent).toBe(lesson);

	const fetched = vi.fn();
	const { fetch } = globalThis;
	vi.stubGlobal('fetch', (input: Request) => {
		fetched(new URL(input.url).pathname);
		return fetch(input);
	});
	demo.world.publish('incident.updated', 'inc_141', 'inc_141');
	await waitFor(() => expect(fetched).toHaveBeenCalledWith('/api/v1/incidents/inc_141/room'));
});

it('asks its quiet questions after the end', async () => {
	await enter('141', undefined, () => ask('inc_141'));
	expect(await screen.findByRole('heading', { name: 'When you have time' })).toBeTruthy();
	expect((await screen.findByRole('link', { name: 'Answer it' })).getAttribute('href')).toBe('#later');
	expect(screen.queryByText('Needs an answer')).toBeNull();
	await fireEvent.input(screen.getByLabelText('Your answer'), { target: { value: 'Only the network.' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Send answer' }));
	await waitFor(() => expect(screen.queryByRole('heading', { name: 'When you have time' })).toBeNull());
	expect(demo.world.db.questions.at(-1)).toMatchObject({ status: 'answered', answer: 'Only the network.' });
});

it.each(['', '#later'])('goes to its quiet questions once they have loaded, if the address is %o', async (hash) => {
	const gone = vi.spyOn(Element.prototype, 'scrollIntoView');
	location.hash = hash;
	onTestFinished(() => {
		gone.mockRestore();
		location.hash = '';
	});
	await enter('141', undefined, () => ask('inc_141'));
	await screen.findByRole('heading', { name: 'When you have time' });
	expect(gone.mock.contexts.some((node) => (node as Element).id === 'later')).toBe(hash === '#later');
});

it("doesn't say that an open incident waits for a quiet question", async () => {
	await enter('142', undefined, () => {
		const { db } = demo.world;
		ask('inc_142');
		db.questions = db.questions.filter((q) => q.quiet);
		db.toolCalls = db.toolCalls.filter((c) => c.status !== 'pending_approval');
		for (const link of db.checkLinks) if (link.incidentId === 'inc_142') link.clearedAt = demo.world.now();
	});
	expect(await screen.findAllByText(/^No check fails any more/)).not.toHaveLength(0);
	expect(screen.queryByText(/what the responder asked is dealt with/)).toBeNull();
	expect(await screen.findAllByText('What else did you change?')).not.toHaveLength(0);
});
