import { afterEach, expect, it, vi } from 'vitest';
import { notificationFor, payloadOf, reportArrival } from './notification.ts';

afterEach(() => vi.unstubAllGlobals());

it('offers to acknowledge when the page can be', () => {
	const { title, options } = notificationFor(
		JSON.stringify({
			title: 'Photos is down',
			body: 'It needs you.',
			url: '/app/incidents/142',
			ackUrl: '/ack/abc',
			urgent: true
		}),
		'/app/'
	);
	expect(title).toBe('Photos is down');
	expect(options.actions?.map((a) => a.action)).toEqual(['ack', 'open']);
	expect(options.requireInteraction).toBe(true);
	expect(options.tag).toBe('/app/incidents/142');
});

it('offers only to open messages that need no answer', () => {
	// What the server sends when someone tests a channel. It has no address, and a notification needs a tag.
	const test = { title: 'Firstline test', body: 'This channel can receive pages.', url: '', urgent: false, final: true };
	const { options } = notificationFor(JSON.stringify(test), '/app/');
	expect(options.actions?.map((a) => a.action)).toEqual(['open']);
	expect(options.requireInteraction).toBe(false);
	expect(options.data).toMatchObject({ url: '/app/' });
	expect(options.tag).toBe('/app/');
});

it.each(['', 'not json', '{}', 'null'])('still shows something for %j', (payload) => {
	expect(notificationFor(payload, '/app/').title).toBe('Firstline needs you');
});

it('reads the form that Safari can show by itself', () => {
	const data = {
		v: 1,
		url: '/app/incidents/142',
		ackUrl: '/ack/abc',
		arrivedUrl: '/ack/abc/arrived',
		urgent: true,
		final: false
	};
	const notification = { title: 'Photos is down', body: 'It needs you.', navigate: '/app/incidents/142', data };
	const want = { ...data, v: undefined, title: 'Photos is down', body: 'It needs you.' };
	// An older Safari doesn't know that form, and passes it on as text.
	const text = JSON.stringify({ web_push: 8030, mutable: true, notification });
	for (const event of [{ data: { text: () => text } }, { data: null, notification: notification as unknown as Notification }]) {
		const { title, options } = notificationFor(payloadOf(event), '/app/');
		expect(title).toBe('Photos is down');
		expect(options.body).toBe('It needs you.');
		expect(options.data).toEqual(want);
	}
	expect(payloadOf({ data: null })).toBe('');
});

it('says that a page arrived, and tries again when it can not', async () => {
	const answers = [Promise.reject(new TypeError('offline')), Promise.resolve({ status: 502 }), Promise.resolve({ status: 204 })];
	const fetch = vi.fn(() => answers.shift());
	vi.stubGlobal('fetch', fetch);
	await reportArrival(undefined);
	expect(fetch).not.toHaveBeenCalled();
	await reportArrival('/ack/abc/arrived', [0, 0, 0, 0]);
	expect(fetch.mock.calls).toEqual(Array(3).fill(['/ack/abc/arrived', { method: 'POST', mode: 'no-cors' }]));
	// The page is on the screen, so this can't fail for the browser.
	fetch.mockReturnValue(Promise.reject(new TypeError('offline')));
	await expect(reportArrival('/ack/abc/arrived', [0])).resolves.toBeUndefined();
});
