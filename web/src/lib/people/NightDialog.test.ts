import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../test-helpers.ts';
import ChannelList from './ChannelList.svelte';

const said = () => toast.list.map((t) => t.text);

beforeEach(() => {
	toast.list = [];
	vi.stubGlobal('isSecureContext', false);
});
afterEach(() => {
	cleanup();
	live.stop();
});

it('asks for a page in two hours, says when it comes, and calls it off', async () => {
	const demo = await signInToDemo('usr_tom');
	const saved = demo.world.db.channels.find((c) => c.id === 'chn_tom_telegram')!;
	Object.assign(saved, { lastError: '', enabled: true });
	render(ChannelList, { userId: 'usr_tom', self: true });
	(await screen.findByRole('button', { name: `Night: will ${saved.name} wake you?` })).click();
	const dialog = within(await screen.findByRole('dialog'));
	dialog.getByRole('button', { name: 'Page me in 2 hours' }).click();
	await dialog.findByText(/^The night test comes at/);
	await waitFor(() => expect(document.activeElement?.textContent).toMatch(/^The night test comes at/));
	expect(said()).toEqual(['The night test comes in 2 hours.']);
	const planned = demo.world.db.channels.find((c) => c.id === saved.id)!.nightTestAt!;
	expect(Math.round((Date.parse(planned) - Date.now()) / 60_000)).toBe(120);
	expect(screen.getByText(/^Night test at/)).toBeTruthy();
	dialog.getByRole('button', { name: 'Call it off' }).click();
	await dialog.findByRole('button', { name: 'Page me in 2 hours' });
	expect(demo.world.db.channels.find((c) => c.id === saved.id)!.nightTestAt).toBeUndefined();
	expect(said()).toEqual(["There's no night test any more."]);
	demo.stop();
});

it('is only offered for channels that a page goes to, and for your own', async () => {
	const demo = await signInToDemo('usr_priya');
	const night = () => screen.queryAllByRole('button', { name: /^Night/ });
	render(ChannelList, { userId: 'usr_tom' });
	await screen.findAllByRole('button', { name: 'Send a test' });
	expect(night()).toHaveLength(0);
	cleanup();
	for (const channel of demo.world.db.channels) channel.enabled = false;
	render(ChannelList, { userId: 'usr_priya', self: true });
	await waitFor(() => expect(screen.getAllByRole('button', { name: /^Send a test/ }).length).toBeGreaterThan(0));
	expect(night()).toHaveLength(0);
	demo.stop();
});

// The last one, because nothing takes its phone away again.
it('says what to set on a phone as soon as it gets its pages', async () => {
	const endpoint = 'https://push.example.com/abc';
	const subscription = { endpoint, toJSON: () => ({ endpoint, keys: { p256dh: 'BA', auth: 'AA' } }) };
	const pushManager = { getSubscription: () => Promise.resolve(null), subscribe: () => Promise.resolve(subscription) };
	vi.stubGlobal('isSecureContext', true);
	vi.stubGlobal('PushManager', class {});
	vi.stubGlobal('Notification', { permission: 'default', requestPermission: () => Promise.resolve('granted') });
	vi.stubGlobal('matchMedia', () => ({ matches: false }));
	vi.stubGlobal('navigator', {
		userAgent: 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Mobile Safari/537.36',
		serviceWorker: { ready: Promise.resolve({ pushManager }), getRegistration: () => Promise.resolve({ pushManager }) }
	});
	const demo = await signInToDemo('usr_tom');
	render(ChannelList, { userId: 'usr_tom', self: true });
	(await screen.findByRole('button', { name: 'Set up this device' })).click();
	const dialog = within(await screen.findByRole('dialog', { name: 'Will Chrome on Android wake you?' }, { timeout: 5_000 }));
	for (const step of ['Install Firstline.', 'Let Chrome work while the phone sleeps.', 'Let pages through Do Not Disturb.'])
		expect(dialog.getByText(step)).toBeTruthy();
	expect(said()).toEqual(['Test sent through Chrome on Android, as loud as an urgent page. Check that it arrived.']);
	demo.stop();
});
