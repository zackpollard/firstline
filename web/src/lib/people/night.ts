import type { Channel } from '#lib/api/index.ts';
import type { Setup, Step } from '#lib/config/setup.ts';
import { can, providerOf } from '#lib/config/catalog.ts';
import { browserName } from './devices.ts';

/** What to set so that a page wakes somebody, and how to try it. */
export type Night = Setup;

const step = (say: string): Step => ({ say });

const louder =
	'Pushover and ntfy can sound in silent mode too. If your phone is silent at night, add one of them as a second channel.';

/** For the browser someone is holding. `installed` means that it runs as an app of its own. */
export function deviceNight(userAgent: string, installed: boolean): Night {
	if (/Android/.test(userAgent)) {
		const browser = browserName(userAgent) ?? 'your browser';
		return {
			steps: [
				...(installed
					? []
					: [
							step(
								`**Install Firstline.** In ${browser}'s menu, press **Add to home screen**.${
									browser === 'Chrome'
										? ' Chrome takes the permission away from sites that send a lot and are hardly ever opened, but never from installed ones.'
										: ''
								}`
							)
						]),
				step(
					`**Let ${browser} work while the phone sleeps.** In the phone's settings, open **Apps**, then ${browser}, then its battery use, and choose **Unrestricted**. Otherwise a page can wait until you pick the phone up.`
				),
				step(
					'**Let pages through Do Not Disturb.** Send a test, hold its notification until the settings come up, and turn on **Override Do Not Disturb** there.'
				)
			],
			test: step('Lock the phone and send a test. It has to sound within a few seconds.'),
			notes: [step(`In silent mode the phone only shows it, whatever you set here. ${louder}`)]
		};
	}
	if (/iPhone|iPad/.test(userAgent))
		return {
			steps: [
				step('**Turn silent mode off at night.** A web page makes no sound through it.'),
				step(
					'**Let pages through your Focus.** In Settings, open **Focus**, then the one you sleep with, then **Apps**, and add Firstline.'
				)
			],
			test: step('Lock the phone and send a test. It has to sound within a few seconds.'),
			notes: [step(louder)]
		};
	return {
		steps: [],
		test: step('Send a test, and see whether you notice it from the next room.'),
		notes: [step('Pages only show up here while the computer is awake. For the night, add your phone too.')]
	};
}

/** For our own app, which knows the settings of the phone it's on. docs/apps.md says that it has to. */
const app: Night = {
	steps: [
		step('**Open the Firstline app on that phone.** It says what would keep a page quiet there, and takes you to the setting.')
	],
	test: step('Switch the phone to silent, lock it and send a test. If it stays quiet, the app says why.'),
	notes: []
};

/** For any other channel. Nothing is known about most of them, so there it's only the test. */
export function channelNight(channel: Pick<Channel, 'kind' | 'device'>): Night {
	if (channel.device?.platform) return app;
	const provider = providerOf('channels', channel.kind);
	const guide = provider?.display.guide;
	return {
		steps: guide?.steps ?? [],
		test: guide?.test ?? step('Lock the phone and send a test. It has to be loud enough to wake you.'),
		notes: can(provider, 'subscription')
			? [step("Every phone has its own settings for this. Open this page on that one to see what they're called there.")]
			: (guide?.notes ?? [])
	};
}
