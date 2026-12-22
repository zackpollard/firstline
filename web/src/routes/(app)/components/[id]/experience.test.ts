import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { api, call } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import Experience from './Experience.svelte';

const failed = 'Restarting the gateway did not restore its missing network.';
const fix = 'When the edge network was missing, docker network connect edge gateway restored connectivity.';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	toast.list = [];
});

/** The responder's runbook of the internet component, loaded again whenever it asks for that. */
async function open(user?: string) {
	demo = await signInToDemo(user);
	const load = async () => {
		const { experience, runbooks } = await call(api.GET('/api/v1/components/{id}', { params: { path: { id: 'cmp_internet' } } }));
		return { versions: experience!, id: 'cmp_internet', runbooks };
	};
	const refresh = async () => void (await view.rerender(await load()));
	const view = render(Experience, { ...(await load()), refresh });
}
const press = (name: string | RegExp) => fireEvent.click(screen.getByRole('button', { name }));
const write = (label: string, value: string) => fireEvent.input(screen.getByLabelText(label), { target: { value } });
const books = () => demo.world.db.experience;
const edited = () => waitFor(() => expect(screen.queryByRole('button', { name: 'Save' })).toBeNull());

it('changes one line with a reason and leaves where it came from alone', async () => {
	await open();
	const before = books()[0]!;
	await press('Edit or pin lines');
	await write('Line 2', `${fix} Check it after a restart.`);
	await press('Save');
	// Without a reason nothing is saved, and the message is where the reason goes.
	const why = screen.getByLabelText(/^Why/);
	await waitFor(() => expect(why.getAttribute('aria-invalid')).toBe('true'));
	expect(books()[0]).toBe(before);

	await write('Why (optional)', 'It came off again once.');
	await press('Save');
	await edited();
	expect(books()[0]).toMatchObject({
		version: before.version + 1,
		by: { kind: 'user', id: 'usr_priya' },
		reason: 'It came off again once.',
		lines: [before.lines[0], { ...before.lines[1], text: `${fix} Check it after a restart.` }]
	});
	expect(screen.getByText('It came off again once.')).toBeTruthy();
});

it('pins a line without asking why, and keeps the pin when its words change', async () => {
	await open();
	await press('Edit or pin lines');
	await fireEvent.click(screen.getByLabelText('Pin line 2'));
	await press('Save');
	await edited();
	expect(books()[0]!.lines.map((l) => l.pinned)).toEqual([false, true]);
	expect(screen.getAllByText('Pinned ·')).toHaveLength(1);

	await press('Edit or pin lines');
	await write('Line 2', 'Connect the edge network again.');
	await write('Why (optional)', 'Shorter.');
	await press('Save');
	await edited();
	expect(books()[0]!.lines[1]).toMatchObject({ text: 'Connect the edge network again.', pinned: true });
});

it('removes a line with a reason, after a chance to keep it', async () => {
	await open();
	await press('Edit or pin lines');
	await press('Remove line 1');
	expect(screen.queryByLabelText('Line 1')).toBeNull();
	await press('Keep line 1');
	expect(screen.getByLabelText<HTMLTextAreaElement>('Line 1').value).toBe(failed);
	await press('Remove line 1');
	await write('Why (optional)', 'It was the wrong gateway.');
	await press('Save');
	await edited();
	expect(books()[0]!.lines.map((l) => l.text)).toEqual([fix]);
	// The history has the words and the reason.
	expect(screen.getByText(failed, { selector: 'del' })).toBeTruthy();
	expect(screen.getByText('It was the wrong gateway.')).toBeTruthy();
});

it("doesn't save over a version it hasn't shown, and keeps what was typed", async () => {
	await open();
	await press('Edit or pin lines');
	await write('Line 1', 'Something else.');
	await write('Why (optional)', 'Mine.');
	const newer = { ...books()[0]!, version: 3, lines: [{ ...books()[0]!.lines[1]!, text: 'Written meanwhile.' }] };
	books().unshift(newer);
	await press('Save');
	expect(await screen.findByText(/^Version 3 was saved while you were editing version 2/)).toBeTruthy();
	expect(await screen.findByText('Read the latest version before editing.')).toBeTruthy();
	expect(screen.getByLabelText<HTMLTextAreaElement>('Line 1').value).toBe('Something else.');
	expect(books()[0]).toBe(newer);

	await press('Cancel');
	await press('Edit or pin lines');
	expect(screen.getByLabelText<HTMLTextAreaElement>('Line 1').value).toBe('Written meanwhile.');
	expect(screen.queryByText(/while you were editing/)).toBeNull();
});

it('shows a viewer the book without a way to change it', async () => {
	await open('usr_mette');
	expect(screen.getByText(fix, { exact: false, selector: 'p[id]' })).toBeTruthy();
	expect(screen.queryByRole('button', { name: 'Edit or pin lines' })).toBeNull();
	const before = structuredClone(demo.world.db.runbooks);
	for (const add of screen.getAllByRole('button', { name: /^Add to The way out/ })) {
		expect(add.getAttribute('aria-disabled')).toBe('true');
		await fireEvent.click(add);
	}
	expect(demo.world.db.runbooks).toEqual(before);
});

it('copies a line to the end of a runbook as it is now, and offers it no more', async () => {
	await open();
	const runbook = demo.world.db.runbooks.find((r) => r.slug === 'internet')!;
	const add = screen.getAllByRole('button', { name: 'Add to The way out' });
	expect(add).toHaveLength(2);
	expect(document.getElementById(add[1]!.getAttribute('aria-describedby')!)?.textContent).toContain(fix);
	// Someone writes in the runbook after this page was loaded.
	demo.world.patch(demo.world.db.runbooks, runbook.id, { body: 'Newer words.' });
	await fireEvent.click(add[1]!);
	await waitFor(() => expect(screen.getAllByRole('button', { name: 'Add to The way out' })).toHaveLength(1));
	const after = demo.world.db.runbooks.find((r) => r.id === runbook.id)!;
	expect(after.body).toBe(`Newer words.\n\n${fix}`);
	expect(books()[0]!.version).toBe(2);
});

it('stays clear of the bar at the top when a chat links to it', async () => {
	const scrolled: Element[] = [];
	const scroll = vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(function (this: Element) {
		scrolled.push(this);
	});
	location.hash = '#learned';
	await open();
	expect(scrolled).toEqual([screen.getByRole('region', { name: 'Responder’s runbook' })]);
	// The bar is 17 high, and more when its text is on two lines.
	expect(scrolled[0]!.className).toContain('scroll-mt-24');
	location.hash = '';
	scroll.mockRestore();
});
