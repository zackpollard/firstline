import { expect, it } from 'vitest';
import { notificationFor } from './notification.ts';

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
