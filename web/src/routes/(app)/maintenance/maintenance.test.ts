import { cleanup, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import StartDialog from './[id]/StartDialog.svelte';
import { extend } from './actions.ts';
import MaintenanceForm from './MaintenanceForm.svelte';

const HOUR = 3_600_000;

describe('maintenance', () => {
	let demo: Awaited<ReturnType<typeof signInToDemo>>;
	beforeEach(async () => {
		demo = await signInToDemo();
	});
	afterEach(() => {
		cleanup();
		live.stop();
		demo.stop();
	});
	const window = (id: string) => demo.world.db.maintenance.find((m) => m.id === id)!;

	it('keeps its length when it starts early, so alerts are not quiet until the planned end', async () => {
		const planned = window('mnt_juno');
		const onclose = vi.fn();
		render(StartDialog, { window: planned, ondone: async () => {}, onclose });
		screen.getByRole('button', { name: 'Start it' }).click();
		await waitFor(() => expect(onclose).toHaveBeenCalled());
		expect(window('mnt_juno').status).toBe('active');
		expect(Math.abs(Date.parse(window('mnt_juno').endsAt) - Date.now() - 3 * HOUR)).toBeLessThan(10_000);
	});

	it('changes what may still change while it runs', async () => {
		const ondone = vi.fn();
		render(MaintenanceForm, { window: window('mnt_printer'), others: [], ondone, oncancel: () => {} });
		expect(screen.queryByLabelText('Starts')).toBeNull();
		const title = screen.getByLabelText<HTMLInputElement>("What's happening?");
		title.value = 'Printer firmware, second try';
		title.dispatchEvent(new InputEvent('input', { bubbles: true }));
		screen.getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(ondone).toHaveBeenCalled());
		expect(window('mnt_printer').title).toBe('Printer firmware, second try');
	});

	it('can be given more time', async () => {
		const before = Date.parse(window('mnt_printer').endsAt);
		await extend(window('mnt_printer'), 30);
		expect(Date.parse(window('mnt_printer').endsAt) - before).toBe(HOUR / 2);
	});
});
