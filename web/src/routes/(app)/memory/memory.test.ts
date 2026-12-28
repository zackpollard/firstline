import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { loadMemories } from '#lib/data/memories.ts';
import { live, shared } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import MemoryTarget from '#lib/parts/MemoryTarget.svelte';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import Disagreement from './[id]/Disagreement.svelte';
import Editor from './Editor.svelte';
import MemoryList from './+page.svelte';
import Review from './Review.svelte';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
beforeEach(async () => {
	demo = await signInToDemo();
	await shared.memories.refresh();
});
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	toast.list = [];
	document.body.innerHTML = '';
});

const memory = (id: string) => ({ ...demo.world.db.memories.find((m) => m.id === id)! });
const button = (name: string | RegExp) => screen.findByRole('button', { name });
const press = async (name: string | RegExp) => (await button(name)).click();
const said = () => toast.list.map((t) => t.text);
/** What someone else does meanwhile. */
const send = (method: string, path: string, body: object) =>
	fetch(new Request(`http://localhost/api/v1${path}`, { method, body: JSON.stringify(body) }));

it('keeps the original incident linked and follows where it was merged', async () => {
	render(MemoryTarget, { id: 'inc_144' });
	expect((await screen.findByRole('link', { name: '#144 Photos is slow' })).getAttribute('href')).toBe('/app/incidents/144');
	expect(screen.getByRole('link', { name: 'Merged into #142' }).getAttribute('href')).toBe('/app/incidents/142');
	await send('POST', '/incidents/inc_142/merge', { into: 143, reason: 'Same disk.' });
	expect((await screen.findByRole('link', { name: 'Merged into #143' })).getAttribute('href')).toBe('/app/incidents/143');
});

it('confirms only the text that was read, not what a live update put in its place', async () => {
	const { rerender } = render(Review, { memory: memory('mem_1') });
	await send('PUT', '/memories/mem_1', { version: 1, body: 'Always stop the database first.' });
	Object.assign(
		demo.world.db.memories.find((m) => m.id === 'mem_1')!,
		{ status: 'unconfirmed', confirmedAt: null }
	);
	await rerender({ memory: memory('mem_1') });
	expect(screen.getByText('Changed while you were reading')).toBeTruthy();

	await press(/^Confirm/);
	await waitFor(() => expect(said()).toEqual([expect.stringContaining('changed while you were reading')]));
	expect(memory('mem_1').status).toBe('unconfirmed');
	expect(screen.queryByText('Changed while you were reading')).toBeNull();

	await press(/^Confirm/);
	await waitFor(() => expect(memory('mem_1').status).toBe('confirmed'));
});

it('confirms a memory that was only linked meanwhile', async () => {
	const { rerender } = render(Review, { memory: memory('mem_1') });
	await send('PUT', '/memories/mem_1', { version: 1, addLinks: [{ relation: 'relates_to', targetId: 'mem_4' }] });
	await rerender({ memory: memory('mem_1') });
	await press(/^Confirm/);
	await waitFor(() => expect(memory('mem_1').status).toBe('confirmed'));
});

const disagree = () => {
	render(ConfirmHost);
	return render(Disagreement, {
		...{ memory: memory('mem_1'), other: memory('mem_3'), incoming: false, refresh: async () => {} }
	});
};

it('keeps one of two memories and retires the other, after saying so', async () => {
	disagree();
	await press(/^Keep this one and retire the other/);
	const dialog = await screen.findByRole('alertdialog');
	expect(dialog.textContent).toContain('It is confirmed in your name.');
	expect(dialog.textContent).toContain('“Photos shares all free space on atlas” is retired');
	expect([memory('mem_1').status, memory('mem_3').status]).toEqual(['unconfirmed', 'confirmed']);
	await press('Keep this one');
	await waitFor(() => expect([memory('mem_1').status, memory('mem_3').status]).toEqual(['confirmed', 'retired']));
	await waitFor(() => expect(said()).toEqual(['Kept this one. “Photos shares all free space on atlas” is retired.']));
});

it('does not retire the other one when it changed after the question', async () => {
	disagree();
	await press(/^Keep this one and retire the other/);
	await screen.findByRole('alertdialog');
	await send('PUT', '/memories/mem_3', { version: 1, body: 'There is a limit after all.' });
	await press('Keep this one');
	await screen.findByText(/changed meanwhile, so this didn't retire it/);
	expect([memory('mem_1').status, memory('mem_3').status]).toEqual(['confirmed', 'confirmed']);
});

const detail = (id: string) => ({
	memory: memory(id),
	links: demo.world.db.memoryLinks.filter((l) => l.fromId === id || l.targetId === id)
});

it('replaces only the version of a memory that was chosen', async () => {
	demo.world.db.memoryLinks = [];
	const ondone = vi.fn();
	render(Editor, { data: detail('mem_1'), ondone, oncancel: () => {} });
	await press('Add link');
	await fireEvent.change(screen.getByLabelText('Relation'), { target: { value: 'supersedes' } });
	const target = screen.getByLabelText('Memory, incident or runbook');
	await fireEvent.input(target, { target: { value: 'free space' } });
	const option = await screen.findByRole('option', { name: /Photos shares all free space/ });
	await fireEvent.pointerUp(option);
	await screen.findByText(/Saving retires the memory this replaces/);

	await send('PUT', '/memories/mem_3', { version: 1, body: 'There is a limit after all.' });
	await press('Save memory');
	await screen.findByText('Memory mem_3 changed. Read it again before replacing it.');
	expect(memory('mem_3').status).toBe('confirmed');
	expect(ondone).not.toHaveBeenCalled();

	await screen.findByText(/There is a limit after all/);
	await press('Replace it as it is now');
	await press('Save memory');
	await waitFor(() => expect(ondone).toHaveBeenCalledOnce());
	expect(memory('mem_3').status).toBe('retired');
});

it('takes no more typing from the moment it saves until it closes', async () => {
	let save = () => {};
	let close = () => {};
	const through = fetch;
	vi.stubGlobal('fetch', async (request: Request) => {
		if (request.method === 'PUT') await new Promise<void>((resolve) => (save = resolve));
		return through(request);
	});
	const ondone = vi.fn(() => new Promise<void>((resolve) => (close = resolve)));
	render(Editor, { data: detail('mem_1'), ondone, oncancel: () => {} });
	const body = screen.getByLabelText<HTMLTextAreaElement>('What you learned');
	const off = () => body.matches(':disabled');
	await fireEvent.input(body, { target: { value: 'Mine' } });
	await press('Save memory');
	await waitFor(() => expect(off()).toBe(true));
	save();
	await waitFor(() => expect(ondone).toHaveBeenCalledOnce());
	expect(off()).toBe(true);
	close();
	await waitFor(() => expect(off()).toBe(false));
	expect(memory('mem_1').body).toBe('Mine');
});

it('gets both directions in one list request and drops retired neighbours', async () => {
	const { signal } = new AbortController();
	const through = fetch;
	const asked = vi.fn((request: Request) => through(request));
	vi.stubGlobal('fetch', asked);
	const list = await loadMemories(signal);
	expect(asked).toHaveBeenCalledTimes(1);
	render(MemoryList);
	expect(await screen.findByText('Contradicted by', { exact: false })).toBeTruthy();
	expect(
		asked.mock.calls.map(([request]) => new URL(request.url).pathname).filter((path) => path.startsWith('/api/v1/memories/'))
	).toEqual([]);
	expect(list.find((m) => m.id === 'mem_1')?.contradictions).toEqual([
		{ id: 'mem_3', title: memory('mem_3').title, incoming: false }
	]);
	expect(list.find((m) => m.id === 'mem_3')?.contradictions).toEqual([
		{ id: 'mem_1', title: memory('mem_1').title, incoming: true }
	]);
	await send('POST', '/memories/mem_3/retire', { version: 1 });
	expect((await loadMemories(signal)).find((m) => m.id === 'mem_1')?.contradictions).toEqual([]);
});

it('reads every page, and starts again when the end of one was deleted meanwhile', async () => {
	const { memories } = demo.world.db;
	const [first] = memories;
	demo.world.db.memories = Array.from({ length: 250 }, (_, i) => ({ ...first!, id: `mem_${i}`, title: `Memory ${i}` }));
	const through = fetch;
	const pages: (string | null)[] = [];
	vi.stubGlobal('fetch', async (request: Request) => {
		const before = new URL(request.url).searchParams.get('before');
		if (pages.push(before) === 2) demo.world.db.memories = demo.world.db.memories.filter((m) => m.id !== before);
		return through(request);
	});
	const list = await loadMemories(new AbortController().signal);
	expect(pages).toEqual([null, 'mem_199', null, 'mem_200']);
	expect(new Set(list.map((m) => m.id)).size).toBe(249);
	expect(list).toHaveLength(249);
});
