import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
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
	post
		.mockResolvedValueOnce({ link: 'https://example.invalid/start', text: '', code: 'once' })
		.mockResolvedValueOnce({ account: '123' });
	const onlink = vi.fn();
	const config = { botToken: 'fake' };
	render(ChatLink, { kind: 'telegram', config, help: 'Press Start', onlink });
	await fireEvent.click(screen.getByRole('button'));
	await vi.advanceTimersByTimeAsync(0);
	expect(post).toHaveBeenLastCalledWith('/api/v1/channels/link', { body: { kind: 'telegram', config } });
	expect(screen.getByRole('timer').textContent).toContain('10:00');
	expect(screen.getByRole('status').textContent).toBe('Waiting for Start.');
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
it('shows what to send when the link can not say it', async () => {
	vi.useFakeTimers();
	post.mockResolvedValue({ link: 'https://example.invalid/bot', text: 'link-code', code: 'link-code', account: '' });
	render(ChatLink, { kind: 'example', config: { key: 'fake' }, help: 'Send the code.', onlink: vi.fn() });
	await fireEvent.click(screen.getByRole('button'));
	await vi.advanceTimersByTimeAsync(0);
	expect(screen.getByRole('region', { name: 'Message to the bot' }).textContent).toBe('link-code');
	expect(screen.getByText('Waiting for your message.')).toBeTruthy();
});
it('says what is wrong with the bot, and needs its settings first', async () => {
	vi.useFakeTimers();
	const view = render(ChatLink, { kind: 'example', config: undefined, help: 'Send the code.', onlink: vi.fn() });
	expect(screen.getByRole<HTMLButtonElement>('button').disabled).toBe(true);
	await view.rerender({ config: { key: 'fake' } });
	post.mockRejectedValueOnce(new ApiError(422, 'Turn on what it needs.'));
	await fireEvent.click(screen.getByRole('button'));
	await vi.advanceTimersByTimeAsync(0);
	expect(screen.getByRole('status').textContent).toBe('Could not link this account. Turn on what it needs.');
	await view.rerender({ config: { key: 'another' } });
	expect(screen.getByRole('status').textContent).toBe('');
});
