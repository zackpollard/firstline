import { flushSync } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import { FakeEventSource } from '../../test-helpers.ts';
import { live } from './live.svelte.ts';
import { resource, SharedResource } from './resource.svelte.ts';

const settle = () => vi.advanceTimersByTimeAsync(0);

describe('resources', () => {
	let stop = () => {};
	const mount = <T>(make: () => T): T => {
		let made!: T;
		stop = $effect.root(() => {
			made = make();
		});
		flushSync();
		return made;
	};

	beforeEach(() => {
		vi.useFakeTimers();
		live.start();
		FakeEventSource.last.open();
	});
	afterEach(() => {
		stop();
		live.stop();
		vi.useRealTimers();
	});

	it('loads again after an event it follows, once for a burst of them', async () => {
		const load = vi.fn(() => Promise.resolve(load.mock.calls.length));
		const it = mount(() => resource(load, { on: ['incident.*'], when: (e) => e.incidentId === 'inc_1' }));
		await settle();
		expect(it.data).toBe(1);

		FakeEventSource.last.send({ seq: 1, type: 'incident.updated', incidentId: 'inc_1' });
		FakeEventSource.last.send({ seq: 2, type: 'incident.resolved', incidentId: 'inc_1' });
		FakeEventSource.last.send({ seq: 3, type: 'incident.updated', incidentId: 'inc_2' });
		FakeEventSource.last.send({ seq: 4, type: 'run.changed', incidentId: 'inc_1' });
		await vi.advanceTimersByTimeAsync(1_000);
		expect(load).toHaveBeenCalledTimes(2);
		expect(it.data).toBe(2);
	});

	it('loads again once it is too old, for as long as somebody looks', async () => {
		const load = vi.fn(() => Promise.resolve(1));
		mount(() => resource(load, { maxAge: 30_000 }));
		await settle();
		await vi.advanceTimersByTimeAsync(29_000);
		expect(load).toHaveBeenCalledOnce();
		await vi.advanceTimersByTimeAsync(31_000);
		expect(load).toHaveBeenCalledTimes(3);
		stop();
		await vi.advanceTimersByTimeAsync(90_000);
		expect(load).toHaveBeenCalledTimes(3);
	});

	it('applies a patch without loading', async () => {
		const load = vi.fn(() => Promise.resolve(['a']));
		const it = mount(() => resource(load, { on: ['message.added'], patch: (list, e) => [...list, String(e.data)] }));
		await settle();
		FakeEventSource.last.send({ seq: 1, type: 'message.added', data: 'b' });
		await vi.advanceTimersByTimeAsync(1_000);
		expect(it.data).toEqual(['a', 'b']);
		expect(load).toHaveBeenCalledOnce();
	});

	it('loads once more when a patch arrives during a load, which would undo it', async () => {
		const answers: ((list: string[]) => void)[] = [];
		const load = vi.fn(() => new Promise<string[]>((resolve) => answers.push(resolve)));
		const it = mount(() => resource(load, { on: ['message.added'], patch: (list, e) => [...list, String(e.data)] }));
		answers[0]!(['a']);
		await settle();
		void it.refresh();
		FakeEventSource.last.send({ seq: 1, type: 'message.added', data: 'b' });
		expect(it.data).toEqual(['a', 'b']);
		answers[1]!(['a']); // From before the message.
		await vi.advanceTimersByTimeAsync(1_000);
		expect(load).toHaveBeenCalledTimes(3);
		answers[2]!(['a', 'b']);
		await settle();
		expect(it.data).toEqual(['a', 'b']);
	});

	it('finishes loading however fast events come in', async () => {
		const load = vi.fn(() => new Promise<string>((resolve) => setTimeout(() => resolve('here'), 1_000)));
		const it = mount(() => resource(load, { on: ['incident.*'] }));
		for (let seq = 1; seq <= 30; seq++) {
			FakeEventSource.last.send({ seq, type: 'incident.updated' });
			await vi.advanceTimersByTimeAsync(100);
		}
		expect(it.data).toBe('here');
		await vi.advanceTimersByTimeAsync(3_000);
		const loads = load.mock.calls.length;
		expect(loads).toBeLessThan(6);
		await vi.advanceTimersByTimeAsync(10_000);
		expect(load).toHaveBeenCalledTimes(loads); // And stops once they do.
	});

	it('loads again after putting in the answer to a write, which may be older than what it replaces', async () => {
		let server = 'mine';
		const it = mount(() => resource(() => Promise.resolve(server), { on: ['settings.changed'] }));
		await settle();
		server = 'theirs';
		FakeEventSource.last.send({ seq: 1, type: 'settings.changed' });
		await vi.advanceTimersByTimeAsync(1_000);
		expect(it.data).toBe('theirs');
		it.set('mine'); // The answer to a write from before theirs. No event comes after this.
		await vi.advanceTimersByTimeAsync(1_000);
		expect(it.data).toBe('theirs');
	});

	it('tries again by itself after the server was down, but not after a refusal', async () => {
		const down = vi.fn<() => Promise<string>>().mockRejectedValueOnce(new ApiError(502, 'Down.')).mockResolvedValue('up');
		const refused = vi.fn<() => Promise<string>>().mockRejectedValue(new ApiError(403, 'No.'));
		const [first] = mount(() => [resource(down), resource(refused)]);
		await settle();
		expect(first!.error?.message).toBe('Down.');
		await vi.advanceTimersByTimeAsync(60_000);
		expect(first!.data).toBe('up');
		expect(refused).toHaveBeenCalledOnce();
	});

	it("doesn't wait for the next try once the connection is back", async () => {
		const load = vi.fn<() => Promise<string>>().mockRejectedValue(new ApiError(502, 'Down.'));
		const it = mount(() => resource(load));
		await vi.advanceTimersByTimeAsync(20_000); // The next try is half a minute away.
		load.mockResolvedValue('up');
		FakeEventSource.last.fail();
		FakeEventSource.last.open();
		await settle();
		expect(it.data).toBe('up');
	});

	it('clears and loads again when what it depends on changes', async () => {
		let id = $state('one');
		const it = mount(() => resource(() => Promise.resolve(id)));
		await settle();
		expect(it.data).toBe('one');
		id = 'two';
		flushSync();
		expect(it.data).toBeUndefined();
		await settle();
		expect(it.data).toBe('two');
	});

	it('ignores the answer to an older question', async () => {
		let id = $state('slow');
		const waits: Record<string, number> = { slow: 500, fast: 10 };
		const it = mount(() =>
			resource(
				() => {
					const asked = id;
					return new Promise<string>((resolve) => setTimeout(() => resolve(asked), waits[asked]));
				},
				{ keep: true }
			)
		);
		id = 'fast';
		flushSync();
		await vi.advanceTimersByTimeAsync(1_000);
		expect(it.data).toBe('fast');
	});

	it('keeps the old data when loading it again fails', async () => {
		const load = vi.fn<() => Promise<string>>().mockResolvedValueOnce('good').mockRejectedValueOnce(new ApiError(500, 'Broken.'));
		const it = mount(() => resource(load));
		await settle();
		await it.refresh();
		expect(it.data).toBe('good');
		expect(it.error?.message).toBe('Broken.');
		expect(it.loading).toBe(false);
	});

	it('loads a shared one once, however many read it, and only while someone does', async () => {
		const load = vi.fn(() => Promise.resolve('people'));
		const shared = new SharedResource(load, { on: ['settings.changed'] });
		expect(load).not.toHaveBeenCalled();
		let seen: (string | undefined)[] = [];
		stop = $effect.root(() => {
			const upper = $derived(shared.data?.toUpperCase());
			$effect(() => void (seen[0] = upper));
			$effect(() => void (seen[1] = shared.data));
		});
		flushSync();
		await settle();
		flushSync();
		expect(seen).toEqual(['PEOPLE', 'people']);
		expect(load).toHaveBeenCalledOnce();

		stop();
		await settle();
		FakeEventSource.last.send({ seq: 1, type: 'settings.changed' });
		await vi.advanceTimersByTimeAsync(1_000);
		expect(load).toHaveBeenCalledOnce();
	});
});
