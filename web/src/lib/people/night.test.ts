import { describe, expect, it } from 'vitest';
import { channelNight, deviceNight, type Night } from './night.ts';

const chrome = 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Mobile Safari/537.36';
const firefox = 'Mozilla/5.0 (Android 15; Mobile; rv:140.0) Gecko/140.0 Firefox/140.0';
const iphone =
	'Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1';
const desktop = 'Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0';

const steps = (night: Night) => night.steps.map((step) => /\*\*(.+?)\*\*/.exec(step.say)?.[1]);

describe('the device someone is holding', () => {
	it.each([
		[
			'Chrome in a tab',
			chrome,
			false,
			['Install Firstline.', 'Let Chrome work while the phone sleeps.', 'Let pages through Do Not Disturb.']
		],
		['Chrome, installed', chrome, true, ['Let Chrome work while the phone sleeps.', 'Let pages through Do Not Disturb.']],
		['another browser', firefox, true, ['Let Firefox work while the phone sleeps.', 'Let pages through Do Not Disturb.']],
		['an iPhone', iphone, true, ['Turn silent mode off at night.', 'Let pages through your Focus.']],
		['a computer', desktop, false, []]
	])('%s gets its own steps', (_, agent, installed, want) => {
		expect(steps(deviceNight(agent, installed))).toEqual(want);
	});

	it('says that a web page stays quiet in silent mode, and what does not', () => {
		for (const agent of [chrome, iphone])
			expect(
				deviceNight(agent, true)
					.notes.map((note) => note.say)
					.join()
			).toMatch(/Pushover and ntfy can sound in silent mode/);
	});
});

it('says what another app needs, and has a test for the ones that say nothing', () => {
	expect(channelNight({ kind: 'ntfy' }).steps[0]?.say).toMatch(/Critical alerts for max priority/);
	expect(channelNight({ kind: 'pushover' }).steps[0]?.say).toMatch(/emergency priority/);
	expect(channelNight({ kind: 'email' })).toMatchObject({ steps: [], notes: [], test: { say: expect.any(String) } });
	const device = { platform: 'android', version: '1.0', arrivedAt: null } as const;
	expect(steps(channelNight({ kind: 'webpush', device }))).toEqual(['Open the Firstline app on that phone.']);
	expect(channelNight({ kind: 'webpush', device: { ...device, platform: '' } })).toMatchObject({
		steps: [],
		notes: [{ say: expect.any(String) }]
	});
});
