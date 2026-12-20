import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { live, shared } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import { moveItems } from './actions.ts';
import ComponentForm from './ComponentForm.svelte';

afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
});

/** The server takes a component as a whole, and empties what's left out. */
it('sends everything along when a component moves in its group', async () => {
	const demo = await signInToDemo();
	const { db, find } = { db: demo.world.db, find: (id: string) => demo.world.find(demo.world.db.components, id) };
	await shared.components.refresh();
	const { position: _, updatedAt: __, ...before } = find('cmp_home-automation');
	expect(before.escalationPolicyId).toBe('esc_alarms');
	const [, down] = moveItems(find('cmp_home-automation'));
	await down!.run!();
	const { position, updatedAt, ...after } = find('cmp_home-automation');
	expect(after).toEqual(before);
	expect(position).not.toBe(_);
	expect(updatedAt).not.toBe(__);
	expect(db.components.filter((c) => c.escalationPolicyId === 'esc_alarms')).toHaveLength(2);
	demo.stop();
});

it('shows which policy pages go through, and changes or clears it', async () => {
	const demo = await signInToDemo();
	const component = () => demo.world.find(demo.world.db.components, 'cmp_home-automation');
	const ondone = vi.fn();
	const edit = async (policy: string) => {
		cleanup();
		render(ComponentForm, { component: component(), ondone, oncancel: () => {} });
		const select = await screen.findByLabelText('Who is paged about it');
		await screen.findByRole('option', { name: 'The default, Everyone at home' });
		expect((select as HTMLSelectElement).selectedOptions[0]!.textContent).toBe(
			component().escalationPolicyId ? 'House alarms' : 'The default, Everyone at home'
		);
		await fireEvent.change(select, {
			target: { value: screen.getByRole<HTMLOptionElement>('option', { name: policy }).value }
		});
		ondone.mockClear();
		screen.getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(ondone).toHaveBeenCalledOnce());
	};
	const before = component();
	await edit('The default, Everyone at home');
	expect(component()).toEqual({ ...before, escalationPolicyId: null, updatedAt: component().updatedAt });
	await edit('House alarms');
	expect(component().escalationPolicyId).toBe('esc_alarms');
	demo.stop();
});

it("keeps what others changed while it's open", async () => {
	const demo = await signInToDemo();
	const { components } = demo.world.db;
	const id = 'cmp_photos';
	const ondone = vi.fn();
	render(ComponentForm, { component: demo.world.find(components, id), ondone, oncancel: () => {} });
	await screen.findByRole('option', { name: 'The default, Everyone at home' });
	demo.world.patch(components, id, { escalationPolicyId: 'esc_alarms', dependsOn: ['cmp_juno'], position: 7 });
	await fireEvent.input(screen.getByLabelText('Description (optional)'), { target: { value: 'Mine' } });
	screen.getByRole('button', { name: 'Save changes' }).click();
	await waitFor(() => expect(ondone).toHaveBeenCalledOnce());
	expect(demo.world.find(components, id)).toMatchObject({
		...{ description: 'Mine', escalationPolicyId: 'esc_alarms', dependsOn: ['cmp_juno'], position: 7, critical: true }
	});
	demo.stop();
});
