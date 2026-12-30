import { readFileSync } from 'node:fs';
import { afterEach, expect, it, vi } from 'vitest';
import { answerFor } from './acknowledge.ts';
import { arrive, read, reportArrival, show, type Alert } from './notification.ts';

afterEach(() => vi.unstubAllGlobals());

const push = (text: string) => ({ data: { text: () => text } });
const page = { title: 'Photos is down', body: 'It needs you.', url: '/app/incidents/142', ackUrl: '/ack/abc', loud: true };

it('offers to acknowledge when the page can be', () => {
	const { title, options } = show(read(push(JSON.stringify(page)), '/app/'));
	expect(title).toBe('Photos is down');
	expect(options.actions?.map((a) => a.action)).toEqual(['ack', 'open']);
	expect(options.tag).toBe('/app/incidents/142');
});

it('takes the place of an earlier page about the same incident', () => {
	const tag = (url: string) => show(read(push(JSON.stringify({ title: 'Photos is down', url })), '/app/')).options.tag;
	for (const place of ['#needs', '#change-tcl_1']) expect(tag(`/app/incidents/142${place}`)).toBe(tag('/app/incidents/142'));
	expect(tag('/app/incidents/9#needs')).not.toBe(tag('/app/incidents/142#needs'));
});

it('needs nothing from the server to be shown', () => {
	const { options } = show(read(push(JSON.stringify(page)), '/app/'));
	for (const picture of [options.icon, options.badge]) expect(picture).toMatch(/^data:image\/png;base64,/);
});

it('keeps a newer page about the same incident when an older one comes later', () => {
	const at = (minute: number, title = 'Photos is down') =>
		read(push(JSON.stringify({ ...page, title, sentAt: `2026-12-24T03:0${minute}:00Z` })), '/app/');
	const newer = at(5, 'Photos is still down');
	const { title, options } = arrive(at(1), [{ data: newer }]);
	expect(title).toBe('Photos is still down');
	expect(options).toMatchObject({ tag: page.url, renotify: false, silent: true, requireInteraction: true, data: newer });
	expect(options.actions?.map((a) => a.action)).toEqual(['ack', 'open']);
	expect(options.vibrate).toBeUndefined();

	// The answer to a press counts as much as the page that it was about.
	const answered = answerFor(newer, { does: 'acknowledged', text: 'Ada' });
	expect(arrive(at(1), [answered.options as { data: unknown }]).title).toBe('Acknowledged by Ada');

	// Otherwise the one that comes is shown, and heard.
	for (const [alert, there] of [
		[newer, [{ data: at(1) }]],
		[at(5), [{ data: newer }]],
		[at(1), []],
		[at(1), [{ data: null }]],
		[at(1), [{ data: { ...newer, sentAt: undefined } }]],
		[{ ...at(1), sentAt: undefined }, [{ data: newer }]]
	] as const) {
		const shown = arrive(alert, [...there]);
		expect(shown.options).toMatchObject({ data: alert, renotify: true });
		expect(shown.options.silent).toBeUndefined();
	}
});

it('offers only to open messages that need no answer', () => {
	// What the server sends when someone tests a channel. It has no address, and a notification needs a tag.
	const test = { title: 'Firstline test', body: 'An urgent page comes like this.', url: '', loud: true, final: true };
	const { options } = show(read(push(JSON.stringify(test)), '/app/'));
	expect(options.actions?.map((a) => a.action)).toEqual(['open']);
	expect(options.data).toMatchObject({ url: '/app/' });
	expect(options.tag).toBe('/app/');
});

it('is only quieter when the server says so', () => {
	const { loud, ...silent } = page;
	for (const [sent, want] of [
		[page, loud],
		[silent, true],
		[{ ...page, loud: false }, false],
		[{ ...page, loud: 'no' }, true]
	] as const) {
		const { options } = show(read(push(JSON.stringify(sent)), '/app/'));
		expect(options.requireInteraction).toBe(want);
		expect(!!options.vibrate).toBe(want);
	}
});

// The apps read the same examples.
it('reads the messages in the contract', () => {
	const examples = JSON.parse(readFileSync('../apps/contract/messages.json', 'utf8')) as {
		name: string;
		text: string;
		shows: Partial<Record<keyof Alert, unknown>>;
	}[];
	for (const { name, text, shows } of examples) {
		if (/of the wrong type|aren't https/.test(name)) continue; // no server sends that, and the browser checks addresses itself
		const alert = read(push(text), '/app/');
		expect(alert.title, name).toBe(shows.title);
		expect(alert.loud, name).toBe(shows.loud);
		expect(alert.ackUrl ?? null, name).toBe(shows.ackUrl);
		expect(alert.arrivedUrl ?? null, name).toBe(shows.arrivedUrl);
		expect(alert.url, name).toBe(shows.url ?? '/app/');
		if (shows.title !== 'Firstline needs you') expect(alert.body, name).toBe(shows.body);
	}
});

it.each(['', 'not json', '{}', 'null'])('still shows something for %j', (payload) => {
	expect(read(push(payload), '/app/')).toMatchObject({ title: 'Firstline needs you', loud: true });
	expect(read({ data: null }, '/app/').title).toBe('Firstline needs you');
});

it('reads the form that Safari can show by itself', () => {
	const data = { v: 1, url: '/app/incidents/142', ackUrl: '/ack/abc', arrivedUrl: '/ack/abc/arrived', loud: false, final: false };
	const notification = { title: 'Photos is down', body: 'It needs you.', navigate: '/app/incidents/142', data };
	const { v: _v, final: _final, ...rest } = data;
	// An older Safari doesn't know that form, and passes it on as text.
	const text = JSON.stringify({ web_push: 8030, mutable: true, notification });
	for (const event of [push(text), { data: null, notification: notification as unknown as Notification }])
		expect(read(event, '/app/')).toEqual({ ...rest, title: 'Photos is down', body: 'It needs you.' });
});

it('says that a page arrived, and tries again when it can not', async () => {
	const answers = [Promise.reject(new TypeError('offline')), ...[502, 429, 204].map((status) => Promise.resolve({ status }))];
	const fetch = vi.fn(() => answers.shift());
	vi.stubGlobal('fetch', fetch);
	await reportArrival(undefined);
	expect(fetch).not.toHaveBeenCalled();
	await reportArrival('/ack/abc/arrived', [0, 0, 0, 0, 0]);
	expect(fetch.mock.calls).toEqual(Array(4).fill(['/ack/abc/arrived', { method: 'POST', signal: expect.any(AbortSignal) }]));
	// The page is on the screen, so this can't fail for the browser.
	fetch.mockReturnValue(Promise.reject(new TypeError('offline')));
	await expect(reportArrival('/ack/abc/arrived', [0])).resolves.toBeUndefined();
});
