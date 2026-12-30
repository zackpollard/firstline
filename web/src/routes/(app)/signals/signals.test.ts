import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import CheckSheet from '#lib/config/CheckSheet.svelte';
import Checks from './checks/+page.svelte';
import Monitors from './monitors/+page.svelte';
import Rules from './rules/+page.svelte';
import Sources from './+page.svelte';

type Demo = Awaited<ReturnType<typeof signInToDemo>>;

const button = (name: string | RegExp) => screen.findByRole('button', { name });
async function fromMenu(menu: string, item: string) {
	(await button(menu)).dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
	(await screen.findByRole('menuitem', { name: item })).click();
}
function type(input: HTMLElement, text: string) {
	(input as HTMLInputElement).value = text;
	input.dispatchEvent(new InputEvent('input', { bubbles: true }));
}

/** Keeps the answer to the next write of the rules back, after the server has taken it. */
function holdSaving() {
	const answer = globalThis.fetch;
	let release = () => {};
	const saved = new Promise<void>((taken) => {
		vi.stubGlobal('fetch', async (request: Request) => {
			if (request.method !== 'PUT') return answer(request);
			vi.stubGlobal('fetch', answer);
			const response = await answer(request);
			const body = await response.text(); // As it was then, whatever changes after it.
			taken();
			await new Promise<void>((resolve) => (release = resolve));
			return new Response(body, { status: response.status, headers: response.headers });
		});
	});
	return { saved, release: () => release() };
}

describe('signals', () => {
	let demo: Demo;
	beforeEach(async () => {
		demo = await signInToDemo();
	});
	afterEach(() => {
		cleanup();
		toast.list = [];
		live.stop();
		demo.stop();
	});

	it('shows how to connect a tool with the exact address, and only once', async () => {
		render(Sources);
		(await button('Connect a source')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Connect a source' });
		within(dialog)
			.getByRole('radio', { name: /^Healthchecks/ })
			.click();
		await waitFor(() => expect(within(dialog).getByLabelText<HTMLInputElement>('Name').value).toBe('Healthchecks'));
		within(dialog).getByRole('button', { name: 'Connect it' }).click();

		const setup = await screen.findByRole('dialog', { name: 'Set up Healthchecks' });
		const made = demo.world.db.sources.at(-1)!;
		expect(setup.textContent).toContain('/ingest/fli_');
		expect(setup.textContent).toContain('"name":$NAME_JSON');
		expect(setup.textContent).toContain('Waiting for the first message');
		within(setup).getAllByRole('button', { name: 'Close' }).at(-1)!.click();

		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		(await button('Nothing yet, see how to set it up')).click();
		const again = await screen.findByRole('dialog', { name: 'Set up Healthchecks' });
		expect(again.textContent).toContain(`It ends in ${made.tokenHint}`);
		expect(again.textContent).not.toContain('/ingest/fli_');
	});

	it('lists checks without a component first, and places one in a press', async () => {
		render(Checks);
		const [first] = await screen.findAllByRole('table');
		expect(first!.getAttribute('aria-label')).toBe('Checks without a component');
		const before = demo.world.db.checks.filter((c) => c.componentId === 'cmp_photos').length;
		(await within(first!).findAllByRole('button', { name: "It's Photos" }))[0]!.click();
		await waitFor(() => expect(demo.world.db.checks.filter((c) => c.componentId === 'cmp_photos')).toHaveLength(before + 1));
	});

	it('previews what a rule takes, and saves nothing before it is told to', async () => {
		render(Rules);
		await screen.findByText(/Decides about 3 checks now: Mail IMAP/);
		(await button('Add a rule')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a rule' });
		type(within(dialog).getByLabelText(/^Named/), 'juno*');
		await within(dialog).findByText('This matches 2 checks');
		within(dialog).getByRole('button', { name: 'Add to the list' }).click();

		await screen.findByText('Not saved yet');
		expect(demo.world.db.checkRules).toHaveLength(3);
		await fromMenu('More for rule 1', 'Remove');
		await screen.findByText('Saving changes 3 checks at once:');
		(await button('Save rules')).click();
		await waitFor(() => expect(demo.world.db.checkRules.map((r) => r.matchName)).toEqual(['atlas *', '*test*', 'juno*']));
		expect(demo.world.db.checks.find((c) => c.name === 'Mail IMAP')!.componentId).toBeNull();
		await waitFor(() => expect(screen.queryByText('Not saved yet')).toBeNull());
	});

	it('does not save over rules that someone else changed meanwhile', async () => {
		render(Rules);
		await screen.findByText(/Decides about 3 checks now: Mail IMAP/);
		await fromMenu('More for rule 3', 'Remove');
		await screen.findByText('Not saved yet');
		demo.world.db.checkRules = demo.world.db.checkRules.slice(0, 1);
		(await button('Save rules')).click();
		await screen.findByText('Someone else changed the rules meanwhile');
		expect(demo.world.db.checkRules).toHaveLength(1);
		(await button('Show theirs and drop mine')).click();
		await waitFor(() => expect(screen.queryByText('Not saved yet')).toBeNull());
		expect(screen.queryByRole('button', { name: 'More for rule 2' })).toBeNull();
	});

	it('can go on saving after a rule was opened for editing during a save', async () => {
		render(Rules);
		await screen.findByText(/Decides about 3 checks now: Mail IMAP/);
		await fromMenu('More for rule 3', 'Remove');
		const { saved, release } = holdSaving();
		(await button('Save rules')).click();
		await saved;
		await fromMenu('More for rule 2', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit rule 2' });
		release();
		await waitFor(() => expect(toast.list.map((t) => t.text).join()).toContain('Rules saved'));
		type(within(dialog).getByLabelText(/^Named/), 'atlas d*');
		within(dialog).getByRole('button', { name: 'Change it in the list' }).click();
		await screen.findByText('Not saved yet');
		expect(screen.queryByText('Someone else changed the rules meanwhile')).toBeNull();

		const { id } = demo.world.db.checkRules[1]!;
		(await button('Save rules')).click();
		await waitFor(() => expect(screen.queryByText('Not saved yet')).toBeNull());
		expect(demo.world.db.checkRules[1]).toMatchObject({ id, matchName: 'atlas d*' });
		expect(demo.world.db.checkRules).toHaveLength(2);
	});

	it('shows what someone else saved before the answer to this save arrived', async () => {
		render(Rules);
		await screen.findByText(/Decides about 3 checks now: Mail IMAP/);
		await fromMenu('More for rule 3', 'Remove');
		const { saved, release } = holdSaving();
		(await button('Save rules')).click();
		await saved;
		demo.world.db.checkRules = demo.world.db.checkRules.slice(0, 1);
		demo.world.publish('settings.changed');
		await screen.findByText('Someone else changed the rules meanwhile'); // The reload is done by now.
		release();
		await waitFor(() => expect(screen.queryByText('Not saved yet')).toBeNull());
		await waitFor(() => expect(screen.getAllByRole('button', { name: /^More for rule/ })).toHaveLength(1));
	});

	it('does not reorder an open rule form under its reader', async () => {
		render(Rules);
		await fromMenu('More for rule 2', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit rule 2' });
		demo.world.db.checkRules = demo.world.db.checkRules.slice(1);
		demo.world.publish('settings.changed');
		await new Promise((resolve) => setTimeout(resolve, 400));
		type(within(dialog).getByLabelText(/^Named/), 'atlas d*');
		within(dialog).getByRole('button', { name: 'Change it in the list' }).click();
		await screen.findByText('Someone else changed the rules meanwhile');
		expect(screen.getAllByRole('button', { name: /^More for rule/ })).toHaveLength(3);
	});

	it('opens a monitor with headers and codes for editing', async () => {
		const monitor = demo.world.db.monitors.find((m) => m.name === 'Wiki')!;
		monitor.config = { ...monitor.config, headers: { 'X-Key': 'a' }, expectStatus: ['200', '401'] };
		render(Monitors);
		await fromMenu('More for Wiki', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Wiki' });
		expect(dialog.textContent).toContain('401');
	});

	it('gives the usual interval of another kind its own unit', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		expect(within(dialog).getByLabelText<HTMLInputElement>('It should report every').value).toBe('1');
		within(dialog)
			.getByRole('radio', { name: /^Website/ })
			.click();
		const every = await within(dialog).findByLabelText<HTMLInputElement>('Look every');
		await waitFor(() => expect(every.value).toBe('1'));
		type(every, '90');
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(every.value).toBe('90');
	});

	it("puts the server's errors about a monitor on its own fields", async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog).getByRole('radio', { name: /^Port/ }).click();
		type(within(dialog).getByLabelText('Name'), 'Database');
		type(await within(dialog).findByLabelText('Host and port'), 'nas.lan');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(() => expect(within(dialog).getByLabelText('Host and port').getAttribute('aria-invalid')).toBe('true'));
		expect(demo.world.db.monitors.some((m) => m.name === 'Database')).toBe(false);
	});

	it('only lets people mute a check that comes from config files', async () => {
		const check = demo.world.db.checks.find((c) => c.managed)!;
		render(CheckSheet, { check, sources: demo.world.db.sources, onclose: () => {}, onchange: async () => {} });
		expect(await screen.findByText(/comes from your config files/)).toBeTruthy();
		expect(screen.queryByLabelText('Name')).toBeNull();
		screen.getByRole('switch', { name: 'Muted' }).click();
		screen.getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(demo.world.db.checks.find((c) => c.id === check.id)!.muted).toBe(true));
	});

	it("shows what to do about an app report's problem, and links to the report and to what the app says", async () => {
		const check = demo.world.db.checks.find((c) => c.externalKey === 'mon_photos-library:problem:9f2c4a71e0b3d585')!;
		render(CheckSheet, { check, sources: demo.world.db.sources, onclose: () => {}, onchange: async () => {} });
		// What the owner wrote for it, in the same words as on the monitor's page.
		expect(await screen.findByText('What to do about it')).toBeTruthy();
		expect(screen.getByText(/Free space on atlas, or move the originals to the pool\./)).toBeTruthy();
		// The app report behind it, worked out from the check's key.
		expect(screen.getByRole('link', { name: 'The app report Photos library' }).getAttribute('href')).toBe(
			'/app/signals/monitors/mon_photos-library'
		);
		// What the app itself says about this problem.
		const more = screen.getByRole('link', { name: 'Read more' });
		expect(more.getAttribute('href')).toBe('https://photos.harbourlane.example/admin/storage');
		expect(more.getAttribute('target')).toBe('_blank');
		expect(more.getAttribute('rel')).toBe('noopener noreferrer');
	});

	it('shows none of that on the own check of an app report', async () => {
		const check = demo.world.db.checks.find((c) => c.externalKey === 'mon_photos-library')!;
		render(CheckSheet, { check, sources: demo.world.db.sources, onclose: () => {}, onchange: async () => {} });
		expect(await screen.findByRole('link', { name: 'Its runs and response times' })).toBeTruthy();
		expect(screen.queryByText('What to do about it')).toBeNull();
		expect(screen.queryByRole('link', { name: 'Read more' })).toBeNull();
		expect(screen.queryByRole('link', { name: /The app report/ })).toBeNull();
	});

	it('wraps a long word in a problem text instead of scrolling sideways', async () => {
		// An app can put an unbroken word in a problem's text; the page wraps it anywhere, not at words only.
		const check = demo.world.db.checks.find((c) => c.externalKey === 'mon_photos-library:problem:9f2c4a71e0b3d585')!;
		Object.assign(check, { name: `Storage ${'x'.repeat(80)} is almost full`, summary: `sha256:${'a'.repeat(80)}` });
		render(Checks);
		const name = await screen.findByRole('button', { name: /Storage x{80}/ });
		expect(name.className).toContain('wrap-anywhere');
		expect(name.className).not.toContain('break-words');
		const summary = screen.getByText(/sha256:a{80}/);
		expect(summary.className).toContain('wrap-anywhere');
		expect(summary.className).not.toContain('break-words');
	});
});
