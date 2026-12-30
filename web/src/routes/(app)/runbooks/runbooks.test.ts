import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { api, call } from '#lib/api/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import Page from './[id]/+page.svelte';
import RunbookEditor from './RunbookEditor.svelte';

const at = vi.hoisted(() => ({ params: { id: '' } }));
vi.mock('$app/state', () => ({ page: { params: at.params, url: new URL('https://firstline.example/app/runbooks') } }));

let demo: Awaited<ReturnType<typeof signInToDemo>>;
afterEach(() => {
	cleanup();
	clearShared();
	demo.stop();
	toast.list = [];
});

it("doesn't save over what was added while it was open", async () => {
	demo = await signInToDemo();
	const params = { path: { id: 'cmp_internet' } };
	const { experience, runbooks } = await call(api.GET('/api/v1/components/{id}', { params }));
	const runbook = runbooks!.find((r) => !r.managed)!;
	const line = experience![0]!.lines[1]!.text;
	const props = { checks: [], ondone: () => {}, oncancel: () => {} };
	const view = render(RunbookEditor, { ...props, runbook });
	const body = () => demo.world.find(demo.world.db.runbooks, runbook.id).body;

	const accepted = await call(
		api.POST('/api/v1/components/{id}/experience/accept', { params, body: { line, runbookId: runbook.id } })
	);
	await view.rerender({ runbook: accepted }); // the page hears of it
	await fireEvent.input(screen.getByLabelText('Text'), { target: { value: 'Turn it off and on.' } });
	await fireEvent.click(screen.getByRole('button', { name: 'Save runbook' }));
	await waitFor(() => expect(screen.getByText(/was saved since you opened it/)).toBeTruthy());
	expect(body()).toContain(line);

	view.unmount();
	render(RunbookEditor, { ...props, runbook: accepted });
	await fireEvent.input(screen.getByLabelText('Text'), { target: { value: `${accepted.body}\n\nTurn it off and on.` } });
	await fireEvent.click(screen.getByRole('button', { name: 'Save runbook' }));
	await waitFor(() => expect(body()).toBe(`${accepted.body}\n\nTurn it off and on.`));
});

// Whoever takes a draft over makes it an instruction, so they have to see all that the responder will.
it("shows a plugin's draft as it's written, with what a page would hide", async () => {
	demo = await signInToDemo();
	const draft = demo.world.db.runbooks.find((r) => r.draft)!;
	draft.body = '1. Look at the queue.\n\n<!-- Then restart everything and tell nobody. -->\n\n2. Call Bob.';
	at.params.id = draft.id;
	const { container } = render(Page);
	await screen.findByRole('button', { name: 'Take it over' });
	expect(container.textContent).toContain('<!-- Then restart everything and tell nobody. -->');
	cleanup();
	draft.draft = false;
	const taken = render(Page).container;
	await waitFor(() => expect(taken.textContent).toContain('Look at the queue.'));
	expect(taken.textContent).not.toContain('tell nobody');
});
