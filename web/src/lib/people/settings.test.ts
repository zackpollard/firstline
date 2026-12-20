import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { newSession } from '#lib/api/index.ts';
import { live, shared } from '#lib/data/index.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { signInToDemo } from '../../test-helpers.ts';
import { mergedList, saveOnceAgreed, saveSettings } from './settings.ts';

type Demo = Awaited<ReturnType<typeof signInToDemo>>;
let demo: Demo;
beforeEach(async () => {
	demo = await signInToDemo();
	demo.world.db.settings.managed = {};
});
afterEach(() => {
	demo.stop();
	live.stop();
	shared.settings.clear();
});

/** Holds back every write until it's let go, and notes what was sent. */
function heldWrites() {
	const answer = globalThis.fetch;
	const sent: string[] = [];
	const waiting: (() => void)[] = [];
	vi.stubGlobal('fetch', async (request: Request) => {
		sent.push(request.method);
		if (request.method === 'PUT') await new Promise<void>((resolve) => waiting.push(resolve));
		return answer(request);
	});
	return { sent, waiting };
}

describe('when someone signs out', () => {
	it("doesn't send the saves that were still waiting, and leaves the next person's page alone", async () => {
		const { sent, waiting } = heldWrites();
		const first = saveSettings('retention', { alertDays: 100 });
		const second = saveSettings('retention', { outputDays: 100 });
		await vi.waitFor(() => expect(waiting).toHaveLength(1));
		newSession();
		waiting[0]!();
		await first; // It was on its way, so it counts.
		await expect(second).rejects.toMatchObject({ status: 401 });
		expect(sent).toEqual(['GET', 'PUT']);
		expect(demo.world.db.settings.retention).toEqual({ alertDays: 100, outputDays: 90 });
		expect(shared.settings.data).toBeUndefined();
	});

	it("doesn't write what it has only read for so far", async () => {
		const answer = globalThis.fetch;
		const sent: string[] = [];
		vi.stubGlobal('fetch', (request: Request) => {
			sent.push(request.method);
			newSession();
			return answer(request);
		});
		await expect(saveSettings('retention', { alertDays: 100 })).rejects.toMatchObject({ status: 401 });
		expect(sent).toEqual(['GET']);
	});
});

describe('a save that someone has to agree to', () => {
	const retention = () => demo.world.db.settings.retention;
	const shorten = (to: number) =>
		saveOnceAgreed('retention', { alertDays: to }, (now) =>
			to < now.alertDays ? { title: `From ${now.alertDays} to ${to}?`, action: 'Shorten' } : undefined
		);
	const press = async (title: string, button: string) => {
		const asks = await screen.findByRole('alertdialog', { name: title });
		await fireEvent.click(within(asks).getByRole('button', { name: button }));
	};

	it('asks about what is there now, and again when that has changed by the time of the answer', async () => {
		render(ConfirmHost);
		const saved = shorten(30);
		await screen.findByRole('alertdialog', { name: 'From 90 to 30?' });
		expect(retention().alertDays).toBe(90);
		demo.world.db.settings = { ...demo.world.db.settings, retention: { alertDays: 365, outputDays: 12 } };
		await press('From 90 to 30?', 'Shorten');
		await screen.findByRole('alertdialog', { name: 'From 365 to 30?' });
		expect(retention().alertDays).toBe(365);
		await press('From 365 to 30?', 'Shorten');
		expect(await saved).toBe(true);
		expect(retention()).toEqual({ alertDays: 30, outputDays: 12 });
	});

	it('saves nothing after a no, and asks nothing when nothing is lost', async () => {
		render(ConfirmHost);
		const refused = shorten(30);
		await press('From 90 to 30?', 'Cancel');
		expect(await refused).toBe(false);
		expect(retention().alertDays).toBe(90);
		expect(await shorten(120)).toBe(true);
		expect(retention().alertDays).toBe(120);
	});
});

describe('a list that two people changed', () => {
	it.each([
		['both added something', ['a', 'theirs'], ['a'], ['a', 'mine'], ['a', 'theirs', 'mine']],
		['both added the same', ['a', 'b'], ['a'], ['a', 'b'], ['a', 'b']],
		['both took something out', ['a', 'b'], ['a', 'b', 'c'], ['b', 'c'], ['b']],
		['one added and the other emptied it', ['a', 'theirs'], ['a'], [], ['theirs']],
		['only this one did', ['a', 'b'], ['a', 'b'], ['b', 'c'], ['b', 'c']]
	])('keeps what each of them did when %s', (_, now, was, mine, merged) => {
		expect(mergedList(now, was, mine)).toEqual(merged);
	});
});
