import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it } from 'vitest';
import { api, call } from '#lib/api/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import RunbookEditor from './RunbookEditor.svelte';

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
