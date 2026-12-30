import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import { session } from '#lib/session.svelte.ts';
import Button from './Button.svelte';
import { confirm } from './confirm.svelte.ts';
import ConfirmHost from './ConfirmHost.svelte';
import Sheet from './Sheet.svelte';
import Switch from './Switch.svelte';
import { toast } from './toast.svelte.ts';
import UiTestForm from './UiTestForm.svelte';
import UiTestTable from './UiTestTable.svelte';

const text = (content: string) => createRawSnippet(() => ({ render: () => `<span>${content}</span>` }));

afterEach(() => {
	cleanup();
	toast.list = [];
});

describe('Button', () => {
	it('works on a promise once, and turns a failure into a toast', async () => {
		let fail = (_: unknown) => {};
		const onclick = vi.fn(() => new Promise((_, reject) => (fail = reject)));
		render(Button, { onclick, children: text('Run') });
		const button = screen.getByRole('button', { name: 'Run' });
		button.click();
		await waitFor(() => expect(button).toHaveProperty('ariaBusy', 'true'));
		button.click();
		expect(onclick).toHaveBeenCalledOnce();

		fail(new ApiError(409, 'It changed since you loaded it.'));
		await waitFor(() => expect(toast.list.map((t) => t.text)).toEqual(['It changed since you loaded it.']));
		await waitFor(() => expect(button.getAttribute('aria-busy')).toBe('false'));
	});

	it('says why it is off, and stays reachable by keyboard', () => {
		const onclick = vi.fn();
		vi.spyOn(session, 'can').mockReturnValue(false);
		render(Button, { onclick, needs: 'admin', children: text('Delete') });
		const button = screen.getByRole('button', { name: 'Delete (This needs the admin role)' });
		expect(button.hasAttribute('disabled')).toBe(false);
		button.click();
		expect(onclick).not.toHaveBeenCalled();
		expect(toast.list.map((t) => t.text)).toEqual(['This needs the admin role.']);
	});

	it('has nothing after hidden text, which would push the label off its centre', () => {
		render(Button, { children: createRawSnippet(() => ({ render: () => '<span class="sr-only">Hidden</span>' })) });
		const nodes = [...screen.getByRole('button').childNodes];
		const after = nodes.slice(nodes.findIndex((n) => n.nodeName === 'SPAN') + 1);
		expect(after.filter((n) => n.nodeType === Node.TEXT_NODE && n.textContent)).toEqual([]);
	});

	it('is no link while it is off', () => {
		render(Button, { href: '/app/', blocked: 'Not yet', children: text('Go') });
		expect(screen.queryByRole('link')).toBeNull();
	});
});

describe('Form', () => {
	it('puts errors on their fields, lists the others, and moves to the first', async () => {
		const send = vi
			.fn()
			.mockRejectedValueOnce(
				new ApiError(422, '2 things need fixing first.', { name: 'Fill this in.', members: 'Add at least one.' })
			);
		render(UiTestForm, { send });
		screen.getByRole('button', { name: 'Add rota' }).click();

		const name = screen.getByRole('textbox', { name: 'Name' });
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBe('true'));
		expect(document.getElementById(name.getAttribute('aria-describedby')!.split(' ').at(-1)!)?.textContent).toContain(
			'Fill this in.'
		);
		expect(document.activeElement).toBe(name);
		const alert = screen.getByRole('alert');
		expect(alert.textContent).toContain('members: Add at least one.');
		expect(alert.textContent).not.toContain('name:');
	});

	it('drops an error once its field changes', async () => {
		const send = vi.fn().mockRejectedValue(new ApiError(422, 'Fill this in.', { name: 'Fill this in.' }));
		render(UiTestForm, { send });
		screen.getByRole('button', { name: 'Add rota' }).click();
		await screen.findByText('Fill this in.');
		const name = screen.getByRole<HTMLInputElement>('textbox', { name: 'Name' });
		name.value = 'Primary';
		name.dispatchEvent(new InputEvent('input', { bubbles: true }));
		await waitFor(() => expect(screen.queryByText('Fill this in.')).toBeNull());
		expect(name.getAttribute('aria-invalid')).toBeNull();
	});

	it('says nothing twice when one field is wrong', async () => {
		render(UiTestForm, { send: vi.fn().mockRejectedValueOnce(new ApiError(422, 'Fill this in.', { name: 'Fill this in.' })) });
		screen.getByRole('button', { name: 'Add rota' }).click();
		await screen.findByText('Fill this in.');
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('reports success once, with a copy of the values', async () => {
		const send = vi.fn().mockResolvedValue(undefined);
		const ondone = vi.fn();
		render(UiTestForm, { send, ondone });
		screen.getByRole('button', { name: 'Add rota' }).click();
		screen.getByRole('button', { name: 'Add rota' }).click();
		await waitFor(() => expect(ondone).toHaveBeenCalledOnce());
		expect(send.mock.calls).toEqual([[{ name: '' }]]);
	});
});

describe('Switch', () => {
	// A browser takes the focus from it while it's disabled, which jsdom doesn't.
	const drop = () => (document.activeElement as HTMLElement).blur();

	it('has the focus again once it saved, so the next press is for it too', async () => {
		const onchange = vi.fn(() => Promise.resolve(drop()));
		render(Switch, { label: 'On', onchange });
		const it = screen.getByRole('switch');
		it.focus();
		it.click();
		await waitFor(() => expect(onchange).toHaveBeenCalledOnce());
		await waitFor(() => expect(document.activeElement).toBe(it));
	});

	it('leaves the focus where somebody went meanwhile', async () => {
		render(Button, { children: text('Next') });
		const next = screen.getByRole('button', { name: 'Next' });
		render(Switch, { label: 'On', onchange: () => Promise.resolve(next.focus()) });
		const it = screen.getByRole<HTMLInputElement>('switch');
		it.focus();
		it.click();
		await waitFor(() => expect(it.disabled).toBe(true));
		await waitFor(() => expect(it.disabled).toBe(false));
		expect(document.activeElement).toBe(next);
	});
});

describe('confirm', () => {
	it('stays open with the reason when the work fails, and can be tried again', async () => {
		render(ConfirmHost);
		const run = vi
			.fn()
			.mockRejectedValueOnce(new ApiError(409, 'An escalation policy still uses this rota.'))
			.mockResolvedValueOnce(undefined);
		const answer = confirm({ title: 'Delete the rota Primary?', action: 'Delete rota', run });
		const dialog = await screen.findByRole('alertdialog', { name: 'Delete the rota Primary?' });
		within(dialog).getByRole('button', { name: 'Delete rota' }).click();
		await within(dialog).findByText('An escalation policy still uses this rota.');
		await waitFor(() =>
			expect(within(dialog).getByRole('button', { name: 'Delete rota' }).getAttribute('aria-busy')).toBe('false')
		);
		within(dialog).getByRole('button', { name: 'Delete rota' }).click();
		expect(await answer).toBe(true);
	});

	it('answers only the question that was asked', async () => {
		render(ConfirmHost);
		let finish = () => {};
		const question = { title: 'Publish?', action: 'Publish', run: () => new Promise<void>((resolve) => (finish = resolve)) };
		const first = confirm(question);
		(await screen.findByRole('button', { name: 'Publish' })).click();
		const second = confirm(question);
		expect(await first).toBe(false);
		finish();
		const settled = vi.fn();
		void second.then(settled);
		await screen.findByRole('button', { name: 'Publish' });
		expect(settled).not.toHaveBeenCalled();
	});

	it('is above a sheet that came after it, with its shade too', async () => {
		render(ConfirmHost);
		render(Sheet, { open: true, title: 'How it reports in', children: text('An address') });
		const sheet = await screen.findByRole('dialog', { name: 'How it reports in' });
		void confirm({ title: 'Replace the address?', action: 'Replace address' });
		const question = await screen.findByRole('alertdialog', { name: 'Replace the address?' });
		// There's no stylesheet here, so the layer is read from the class.
		const layer = (element: Element) => Number(/(?:^|\s)z-(\d+)/.exec(element.className)![1]);
		const shade = document.querySelector('[data-alert-dialog-overlay]')!;
		for (const part of [question, shade]) expect(layer(part)).toBeGreaterThan(layer(sheet));
	});

	it('does nothing when it is cancelled', async () => {
		render(ConfirmHost);
		const run = vi.fn();
		const answer = confirm({ title: 'Delete it?', action: 'Delete', run });
		(await screen.findByRole('button', { name: 'Cancel' })).click();
		expect(await answer).toBe(false);
		expect(run).not.toHaveBeenCalled();
	});
});

describe('Table', () => {
	const names = () =>
		screen
			.getAllByRole('row')
			.slice(1)
			.map((row) => within(row).getAllByRole('cell')[0]!.textContent?.trim());

	it('sorts by a column, then the other way round', async () => {
		render(UiTestTable, {
			rows: [
				{ name: 'b', size: 10 },
				{ name: 'a', size: 9 },
				{ name: 'c', size: 100 }
			]
		});
		expect(names()).toEqual(['b', 'a', 'c']);
		screen.getByRole('button', { name: 'Size' }).click();
		await waitFor(() => expect(names()).toEqual(['a', 'b', 'c']));
		expect(screen.getByRole('columnheader', { name: 'Size' }).getAttribute('aria-sort')).toBe('ascending');
		screen.getByRole('button', { name: 'Size' }).click();
		await waitFor(() => expect(names()).toEqual(['c', 'b', 'a']));
	});

	it('keeps rows under the heading of their group, also when they are sorted', async () => {
		const rows = ['old b', 'new b', 'old a', 'new a'].map((name, size) => ({ name, size }));
		render(UiTestTable, { rows, group: (row: { name: string }) => row.name.split(' ')[0]! });
		const all = () =>
			screen
				.getAllByRole('row')
				.slice(1)
				.map((row) => row.firstElementChild!.textContent.replaceAll(/\s+/g, ' ').trim());
		expect(all()).toEqual(['old 2', 'old b', 'old a', 'new 2', 'new b', 'new a']);
		screen.getByRole('button', { name: 'Name' }).click();
		await waitFor(() => expect(all()).toEqual(['old 2', 'old a', 'old b', 'new 2', 'new a', 'new b']));
	});
});
