import { beforeEach, describe, expect, it, vi } from 'vitest';
import { subscribeToPush } from './push.ts';

const KEY = '-_8B'; // The bytes fb ff 01.

describe('subscribeToPush', () => {
	const subscription = (bytes: number[], endpoint: string) => ({
		options: { applicationServerKey: new Uint8Array(bytes).buffer },
		unsubscribe: vi.fn().mockResolvedValue(true),
		toJSON: () => ({ endpoint })
	});
	const manager = { getSubscription: vi.fn(), subscribe: vi.fn() };
	const requestPermission = vi.fn();

	beforeEach(() => {
		requestPermission.mockResolvedValue('granted');
		manager.subscribe.mockReset().mockResolvedValue(subscription([251, 255, 1], 'new'));
		vi.stubGlobal('Notification', { requestPermission });
		Object.defineProperty(navigator, 'serviceWorker', {
			configurable: true,
			value: { ready: Promise.resolve({ pushManager: manager }) }
		});
	});

	it('keeps a subscription that works', async () => {
		const existing = subscription([251, 255, 1], 'existing');
		manager.getSubscription.mockResolvedValue(existing);
		expect(await subscribeToPush(KEY)).toEqual({ endpoint: 'existing' });
		expect(existing.unsubscribe).not.toHaveBeenCalled();
	});

	it("replaces one made for another server's key", async () => {
		const existing = subscription([1, 2, 3], 'existing');
		manager.getSubscription.mockResolvedValue(existing);
		expect(await subscribeToPush(KEY)).toEqual({ endpoint: 'new' });
		expect(existing.unsubscribe).toHaveBeenCalledOnce();
	});

	it('changes nothing when the person says no', async () => {
		requestPermission.mockResolvedValue('denied');
		expect(await subscribeToPush(KEY)).toBeUndefined();
		expect(manager.subscribe).not.toHaveBeenCalled();
	});
});
