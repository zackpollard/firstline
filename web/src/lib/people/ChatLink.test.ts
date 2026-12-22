import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import ChatLink from './ChatLink.svelte';
const post = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/index.ts', async (load) => ({
	...(await load<typeof import('#lib/api/index.ts')>()),
	api: { POST: post },
	call: (value: unknown) => value
}));
vi.mock('qrcode', () => ({ toDataURL: async () => 'data:image/png;base64,AAAA' }));
afterEach(() => {
	cleanup();
	vi.useRealTimers();
	post.mockReset();
});
it('counts down and reports Start without another click', async () => {
	vi.useFakeTimers();
	post.mockResolvedValueOnce({ link: 'https://example.invalid/start', code: 'once' }).mockResolvedValueOnce({ account: '123' });
	const onlink = vi.fn();
	render(ChatLink, { kind: 'telegram', token: 'fake', help: 'Press Start', onlink });
	await fireEvent.click(screen.getByRole('button'));
	await vi.advanceTimersByTimeAsync(0);
	expect(screen.getByRole('timer').textContent).toContain('10:00');
	await vi.advanceTimersByTimeAsync(1000);
	expect(onlink).toHaveBeenCalledWith('123', 'once');
	expect(screen.queryByRole('link')).toBeNull();
});
it('uses the token that a channel has already', async () => {
	vi.useFakeTimers();
	post.mockResolvedValueOnce({ link: 'https://example.invalid/start', code: 'once' }).mockResolvedValueOnce({ account: '123' });
	const onlink = vi.fn();
	render(ChatLink, { kind: 'telegram', channelId: 'chn_1', help: 'Press Start', onlink });
	await fireEvent.click(screen.getByRole('button'));
	await vi.advanceTimersByTimeAsync(1000);
	expect(post.mock.calls[0]).toEqual(['/api/v1/channels/link', { body: { kind: 'telegram', channelId: 'chn_1' } }]);
	expect(onlink).toHaveBeenCalledWith('123', 'once');
	expect(screen.getByRole('status').textContent).toBe('Linked.');
});
