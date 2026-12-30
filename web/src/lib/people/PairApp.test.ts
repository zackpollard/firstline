import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Channel } from '#lib/api/index.ts';
import PairApp from './PairApp.svelte';

const post = vi.hoisted(() => vi.fn());
const remove = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/index.ts', async (load) => ({
	...(await load<typeof import('#lib/api/index.ts')>()),
	api: { POST: post, DELETE: remove },
	call: (value: unknown) => value
}));
vi.mock('qrcode', () => ({ toDataURL: async () => 'data:image/png;base64,AAAA' }));

const phone = (id: string, name: string, platform = 'android') =>
	({ id, name, kind: 'webpush', device: { platform, version: '1.0', arrivedAt: null } }) as Channel;
const onnight = vi.fn();
const link = 'firstline://pair?code=once&server=https%3A%2F%2Ffirstline.example.com&v=1';

beforeEach(() => {
	vi.useFakeTimers();
	post.mockResolvedValue({ link, expiresAt: new Date(Date.now() + 600_000).toISOString() });
});
afterEach(() => {
	cleanup();
	vi.useRealTimers();
	post.mockReset();
});

async function open(channels: Channel[]) {
	const view = render(PairApp, { channels, onnight });
	await fireEvent.click(screen.getByRole('button', { name: 'Pair a phone' }));
	await vi.advanceTimersByTimeAsync(0);
	return view;
}

it('shows a code until the phone is there', async () => {
	const old = [phone('chn_1', 'Old phone'), phone('chn_2', 'Laptop', '')];
	const { rerender } = await open(old);
	expect(post).toHaveBeenCalledWith('/api/v1/channels/pairing');
	expect(screen.getByRole('img')).toBeTruthy();
	expect(screen.getByRole('link').getAttribute('href')).toBe(link);
	expect(screen.getByRole('timer').textContent).toContain('10:00');
	await rerender({ channels: [...old, phone('chn_3', 'Pixel 9')] });
	expect(screen.getByRole('status').textContent).toContain('Pixel 9 is paired');
	expect(screen.queryByRole('img')).toBeNull();
	await fireEvent.click(screen.getByRole('button', { name: 'Will it wake you?' }));
	expect(onnight).toHaveBeenCalledWith(expect.objectContaining({ id: 'chn_3' }));
});

it('recognises a paired iPhone too', async () => {
	const { rerender } = await open([]);
	await rerender({ channels: [phone('chn_1', 'My phone', 'ios')] });
	expect(screen.getByRole('status').textContent).toContain('My phone is paired');
});

it('shows what to type for a phone that cannot scan', async () => {
	await open([]);
	expect(screen.getByText('https://firstline.example.com')).toBeTruthy();
	expect(screen.getByText('once')).toBeTruthy();
	expect(screen.getByRole('button', { name: 'Copy the link' })).toBeTruthy();
});

it('speaks of no app that nobody can install', async () => {
	const { container } = render(PairApp, { channels: [], onnight });
	expect(container.textContent).toContain('Android');
	expect(screen.getByRole('link', { name: 'How to install the app' }).getAttribute('href')).toMatch(/docs\/android\.md$/);
	await fireEvent.click(screen.getByRole('button', { name: 'Pair a phone' }));
	await vi.advanceTimersByTimeAsync(0);
	expect(container.textContent).toContain('Android');
	expect(container.textContent).not.toMatch(/iphone|ios/i);
});

it('takes a code away that no longer works', async () => {
	await open([]);
	await vi.advanceTimersByTimeAsync(600_000);
	expect(screen.queryByRole('img')).toBeNull();
	expect(screen.getByRole('status').textContent).toContain('expired');
});

it('makes a code useless when it is called off', async () => {
	await open([]);
	await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
	await vi.advanceTimersByTimeAsync(0);
	expect(remove).toHaveBeenCalledWith('/api/v1/channels/pairing');
	expect(screen.queryByRole('img')).toBeNull();
});
