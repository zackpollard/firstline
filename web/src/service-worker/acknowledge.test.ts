import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { acknowledge, answerFor } from './acknowledge.ts';

const LINK = 'https://firstline.example/ack/abc';
const post = vi.fn<typeof fetch>();
const says = (status: number, body: unknown) => new Response(typeof body === 'string' ? body : JSON.stringify(body), { status });
const done = { v: 1, status: 'acknowledged', by: 'Ada' };

beforeEach(() => {
	vi.useFakeTimers();
	vi.stubGlobal('fetch', post.mockReset());
	// The real one doesn't follow the clock of the test.
	vi.spyOn(AbortSignal, 'timeout').mockImplementation((after) => {
		const controller = new AbortController();
		setTimeout(() => controller.abort(), after);
		return controller.signal;
	});
});
afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

it('presses the button behind the link once', async () => {
	post.mockResolvedValue(says(200, done));
	expect(await acknowledge(LINK)).toEqual({ does: 'acknowledged', text: 'Ada' });
	expect(post).toHaveBeenCalledOnce();
	const asked = { method: 'POST', redirect: 'manual', headers: { Accept: 'application/json' } };
	expect(post).toHaveBeenCalledWith(LINK, expect.objectContaining(asked));
});

// The apps go by the same examples. A sign-in page or a proxy must never look like success.
const { answers } = JSON.parse(readFileSync('../apps/contract/answers.json', 'utf8')) as {
	answers: { name: string; request: string; status: number; body?: unknown; text?: string; does: string }[];
};
it.each(answers.filter((a) => a.request === 'POST /ack/abc'))('does what the contract says: $name', async (a) => {
	post.mockImplementation(() => Promise.resolve(says(a.status, a.body ?? a.text)));
	const outcome = acknowledge(LINK);
	await vi.advanceTimersByTimeAsync(9_000);
	expect((await outcome).does).toBe(a.does);
	if (a.does === 'again') expect(post.mock.calls.length).toBeGreaterThan(3);
	else expect(post).toHaveBeenCalledOnce();
});

it("doesn't take somebody's sign-in page for success", async () => {
	// What a browser makes of a redirect that it was told not to follow.
	post.mockImplementation(() => Promise.resolve(Response.error()));
	const outcome = acknowledge(LINK);
	await vi.advanceTimersByTimeAsync(9_000);
	expect(await outcome).toEqual({ does: 'again' });
});

it('tries again while the phone gets back online', async () => {
	post
		.mockRejectedValueOnce(new TypeError('offline'))
		.mockResolvedValueOnce(says(503, 'away'))
		.mockResolvedValue(says(200, done));
	const outcome = acknowledge(LINK);
	await vi.advanceTimersByTimeAsync(2_000);
	expect((await outcome).does).toBe('acknowledged');
	expect(post).toHaveBeenCalledTimes(3);
});

it('gives up while a window may still be opened', async () => {
	// A link that hangs, and one that fails at once every time.
	for (const fail of [
		(_: unknown, init?: RequestInit) =>
			new Promise<Response>((_, reject) => init?.signal?.addEventListener('abort', () => reject(new Error('too slow')))),
		() => Promise.reject(new TypeError('offline'))
	]) {
		post.mockImplementation(fail);
		const settled = vi.fn();
		void acknowledge(LINK).then(settled);
		await vi.advanceTimersByTimeAsync(9_000);
		expect(settled).toHaveBeenCalledWith({ does: 'again' });
	}
});

describe('the answer in place of the page', () => {
	const alert = { title: 'Photos is down', body: 'It needs you.', url: '/app/incidents/142', ackUrl: '/ack/abc', loud: false };

	it('makes no sound when it worked', () => {
		const { title, options } = answerFor(alert, { does: 'acknowledged', text: 'Grace' }, '/app/');
		expect(title).toBe('Acknowledged by Grace');
		expect(options).toMatchObject({ body: 'Photos is down', silent: true, renotify: false, tag: '/app/incidents/142' });
		expect(options.requireInteraction).toBe(false);
		expect(options.vibrate).toBeUndefined(); // a browser refuses to show a silent one that vibrates
		expect(options.actions?.map((a) => a.action)).toEqual(['open']);
		expect(options.data).toMatchObject({ url: '/app/incidents/142' });
		expect(answerFor(alert, { does: 'acknowledged' }, '/app/').title).toBe('Acknowledged');
	});

	it('says that the page is over, and leaves a newer one about the incident alone', () => {
		const { title, options } = answerFor(alert, { does: 'ended', text: 'A newer page replaced it.' }, '/app/');
		expect(title).toBe('Photos is down');
		expect(options).toMatchObject({ body: 'A newer page replaced it.', silent: true, renotify: false });
		expect(options.tag).not.toBe('/app/incidents/142');
		expect(options.actions?.map((a) => a.action)).toEqual(['open']);
	});

	it('is loud when it failed, and can be pressed again', () => {
		for (const [outcome, why] of [
			[{ does: 'again' }, "Firstline can't be reached, and goes on paging."],
			[{ does: 'show', text: 'Open Firstline to do it.' }, 'Open Firstline to do it.']
		] as const) {
			const { title, options } = answerFor(alert, outcome, '/app/');
			expect(title).toBe('Not acknowledged');
			expect(options.body).toBe(`Photos is down\n${why}`);
			expect(options).toMatchObject({ renotify: true, requireInteraction: true, tag: '/app/incidents/142' });
			expect(options.silent).toBeUndefined();
			expect(options.actions?.map((a) => a.action)).toEqual(['ack', 'open']);
			expect(options.data).toMatchObject({ url: '/app/incidents/142', ackUrl: '/ack/abc' });
		}
	});
});
