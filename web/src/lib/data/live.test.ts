import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FakeEventSource } from '../../test-helpers.ts';
import { live } from './live.svelte.ts';

const event = (seq: number) => ({ seq, type: 'incident.updated', incidentId: 'inc_1' }) as const;

describe('live updates', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal(
			'fetch',
			vi.fn(() => Promise.resolve(Response.json({})))
		);
		FakeEventSource.all = [];
		live.start();
		FakeEventSource.last.open();
	});
	afterEach(() => {
		live.stop();
		vi.useRealTimers();
	});

	it('delivers each event once, whether it has a name or not', () => {
		const heard = vi.fn();
		const stop = live.onEvent(heard);
		FakeEventSource.last.send(event(1));
		FakeEventSource.last.onmessage!(new MessageEvent('message', { data: JSON.stringify(event(2)) }));
		FakeEventSource.last.send(event(2)); // Sent again after a reconnection.
		stop();
		FakeEventSource.last.send(event(3));
		expect(heard.mock.calls.map(([e]) => e.seq)).toEqual([1, 2]);
	});

	it('loads everything again when it connects, because pages were loading meanwhile', () => {
		live.stop();
		const reload = vi.fn();
		const stop = live.onConnect(reload);
		live.start();
		expect(reload).not.toHaveBeenCalled();
		FakeEventSource.last.open();
		expect(reload).toHaveBeenCalledOnce();
		stop();
	});

	it('says nothing about a drop that heals quickly, but loads everything again', () => {
		const reload = vi.fn();
		const stop = live.onConnect(reload);
		FakeEventSource.last.fail();
		vi.advanceTimersByTime(3_000);
		FakeEventSource.last.open();
		vi.advanceTimersByTime(10_000);
		expect(live.lost).toBe(false);
		expect(reload).toHaveBeenCalledOnce();
		expect(FakeEventSource.all).toHaveLength(1); // The browser did it, with Last-Event-ID.
		stop();
	});

	it('reports a drop that lasts', () => {
		FakeEventSource.last.fail();
		vi.advanceTimersByTime(4_000);
		expect(live.lost).toBe(true);
		FakeEventSource.last.open();
		expect(live.lost).toBe(false);
	});

	it('starts a new stream after the server refused one, and loads everything again', () => {
		const reload = vi.fn();
		const stop = live.onConnect(reload);
		FakeEventSource.last.fail({ refused: true });
		vi.advanceTimersByTime(1_000);
		expect(FakeEventSource.all).toHaveLength(2);
		FakeEventSource.last.fail({ refused: true });
		vi.advanceTimersByTime(1_999);
		expect(FakeEventSource.all).toHaveLength(2); // Waits longer each time.
		vi.advanceTimersByTime(1);
		FakeEventSource.last.open();
		expect(reload).toHaveBeenCalledOnce();
		stop();
	});

	it('accepts events from a server that counts from the start again', () => {
		const heard = vi.fn();
		const stop = live.onEvent(heard);
		FakeEventSource.last.send(event(500));
		FakeEventSource.last.fail();
		FakeEventSource.last.open();
		FakeEventSource.last.send(event(1));
		expect(heard).toHaveBeenCalledTimes(2);
		stop();
	});

	it('opens nothing after it was stopped', () => {
		FakeEventSource.last.fail({ refused: true });
		live.stop();
		vi.advanceTimersByTime(60_000);
		window.dispatchEvent(new Event('online'));
		expect(FakeEventSource.all).toHaveLength(1);
		expect(live.lost).toBe(false);
	});
});
