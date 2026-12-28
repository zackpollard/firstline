import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import type { Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live, shared } from '#lib/data/index.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../test-helpers.ts';
import ResponderPage from '../responder/+page.svelte';
import StatusPage from './+page.svelte';
import DetectionPage from './detection/+page.svelte';
import PagingPage from './paging/+page.svelte';
import PublishingPage from './publishing/+page.svelte';
import RetentionPage from './retention/+page.svelte';

type Demo = Awaited<ReturnType<typeof signInToDemo>>;
type Settings = Demo['world']['db']['settings'];
type Section = Exclude<keyof Settings, 'managed'>;

const said = () => toast.list.map((t) => t.text).join();
const press = (name: string | RegExp) => screen.getByRole('button', { name }).click();
const type = async (label: string | RegExp, value: string) =>
	fireEvent.input(await screen.findByLabelText(label), { target: { value } });

beforeEach(() => {
	toast.list = [];
	shared.settings.clear();
});
afterEach(() => {
	cleanup();
	live.stop();
});

/** Nothing here is as it starts out, so a field that goes back to its default shows. */
const unusual = {
	statusPage: {
		...{ title: 'Harbour', description: 'Up or down?', logoUrl: '/logo.svg', supportUrl: 'mailto:help@example.com' },
		...{ accentColor: '#336699', timezone: 'Europe/Lisbon', historyDays: 30, showUptime: false, subscriptions: true },
		...{ neverSay: ['Blue Sky'], privateMatches: ['internal.example'] }
	},
	correlation: { graceSeconds: 90, groupSeconds: 120, reopenSeconds: 1200, resolveSeconds: 180, unmapped: 'ignore' },
	paging: { onOpenSeverity: 'minor', alwaysSeverity: 'major', unresolvedMinutes: 45, remindMinutes: 15 },
	responder: {
		...{
			enabled: true,
			web: true,
			engine: 'anthropic',
			model: 'haiku',
			mode: 'autonomous',
			minSeverity: 'major',
			maxConcurrent: 5
		},
		...{ maxMinutes: 25, maxActions: 7, maxCostUsd: 2.5, instructions: 'Leave the films alone.' }
	},
	publish: {
		targets: [
			{ id: 'local', kind: 'directory', path: '/srv/status', enabled: true },
			{ id: 'pages', kind: 'github', repository: 'example/status', secretName: 'gh', enabled: true }
		]
	},
	retention: { alertDays: 120, outputDays: 45 }
} as unknown as Omit<Settings, 'managed'>;

/** One change in each section, made the way a person makes it, with what it should come to. */
const changes: {
	section: Section;
	what: string;
	page: Component;
	act: () => Promise<unknown>;
	expected: object;
	/** What somebody else changes after this page was loaded. */
	theirs: object;
}[] = [
	{
		...{ section: 'statusPage', what: 'the title', page: StatusPage, expected: { title: 'Example' } },
		theirs: { description: 'Theirs', neverSay: ['Blue Sky', 'Osprey'] },
		act: async () => {
			await type('Title', 'Example');
			press('Save status page');
		}
	},
	{
		...{ section: 'statusPage', what: 'the words nobody may publish', page: StatusPage },
		...{ expected: { neverSay: ['Blue Sky', 'Red Door'] }, theirs: { historyDays: 60 } },
		act: async () => {
			const box = screen.getByLabelText('Words nobody may publish (optional)');
			await fireEvent.input(box, { target: { value: 'Red Door' } });
			await fireEvent.keyDown(box, { key: 'Enter' });
			press('Save status page');
		}
	},
	{
		...{ section: 'correlation', what: 'what happens to unmapped checks', page: DetectionPage },
		...{ expected: { unmapped: 'incident' }, theirs: { resolveSeconds: 240 } },
		act: async () => {
			(screen.getByRole('radio', { name: /^Open an incident/ }) as HTMLInputElement).click();
			press('Save detection');
		}
	},
	{
		...{ section: 'paging', what: 'what is urgent', page: PagingPage },
		...{ expected: { alwaysSeverity: 'never' }, theirs: { remindMinutes: 5, unresolvedMinutes: 10 } },
		act: async () => {
			await fireEvent.change(screen.getByLabelText('Urgent, so they may wake someone'), { target: { value: 'never' } });
			press('Save paging');
		}
	},
	{
		...{ section: 'retention', what: 'how long alerts are kept', page: RetentionPage },
		...{ expected: { alertDays: 200 }, theirs: { outputDays: 50 } },
		act: async () => {
			await type('Days to keep alerts', '200');
			press('Save retention');
		}
	},
	{
		...{ section: 'responder', what: 'turning it off', page: ResponderPage },
		...{ expected: { enabled: false }, theirs: { maxActions: 9 } },
		act: async () => {
			press('Turn off');
			within(await screen.findByRole('alertdialog'))
				.getByRole('button', { name: 'Turn off' })
				.click();
		}
	},
	{
		...{ section: 'responder', what: 'the mode', page: ResponderPage },
		...{ expected: { mode: 'observe' }, theirs: { instructions: 'Theirs' } },
		act: async () => {
			(screen.getByRole('radio', { name: /^Observe/ }) as HTMLInputElement).click();
			(await screen.findByRole('button', { name: 'Switch to observe' })).click();
		}
	},
	{
		...{ section: 'responder', what: 'the engine', page: ResponderPage },
		...{ expected: { engine: 'claude-code' }, theirs: { model: 'opus' } },
		act: async () => (screen.getByRole('radio', { name: /^Claude Code/ }) as HTMLInputElement).click()
	},
	{
		...{ section: 'responder', what: 'web access', page: ResponderPage },
		...{ expected: { web: false }, theirs: { maxMinutes: 40 } },
		act: async () => {
			await fireEvent.click(screen.getByLabelText('Read public pages and search the web'));
			press('Save');
		}
	},
	{
		...{ section: 'responder', what: 'a limit', page: ResponderPage },
		...{ expected: { maxMinutes: 40 }, theirs: { maxConcurrent: 2, maxCostUsd: 9 } },
		act: async () => {
			await type('Minutes of work', '40');
			press('Save limits');
		}
	},
	{
		...{ section: 'responder', what: 'the instructions', page: ResponderPage },
		...{ expected: { instructions: 'Films matter now.' }, theirs: { mode: 'assist' } },
		act: async () => {
			await type('Instructions (optional)', 'Films matter now.');
			press('Save instructions');
		}
	},
	{
		...{ section: 'publish', what: 'one place', page: PublishingPage },
		...{
			expected: {
				targets: [
					{ id: 'local', enabled: false },
					{ id: 'pages', enabled: true, branch: 'web' }
				]
			}
		},
		theirs: { targets: [unusual.publish.targets[0], { ...unusual.publish.targets[1], branch: 'web' }] },
		act: async () => (screen.getByRole('switch', { name: 'Publish to local' }) as HTMLInputElement).click()
	}
];

/** The server takes a section as a whole and puts what's left out back to its default. */
describe('saving one thing leaves the rest of its section alone', () => {
	it.each(changes)('$section: $what', async ({ section, page, act, expected, theirs }) => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		db.settings = structuredClone({ ...unusual, managed: {} }) as Settings;
		const others = structuredClone({ ...db.settings, [section]: undefined });
		render(ConfirmHost);
		render(page);
		await waitFor(() => expect(shared.settings.data?.statusPage.title).toBe('Harbour'));
		await screen.findAllByRole('button', { name: /^(Save|Turn off|Publish now)/ });

		db.settings = { ...db.settings, [section]: { ...db.settings[section], ...structuredClone(theirs) } };
		await act();
		await waitFor(() => expect(said()).not.toBe(''));

		const wanted = { ...unusual[section], ...theirs, ...expected };
		if (section === 'publish') expect(db.settings.publish).toMatchObject(expected);
		else expect(db.settings[section]).toEqual(wanted);
		expect({ ...db.settings, [section]: undefined }).toEqual(others);
		demo.stop();
	});

	it('shows what somebody else changed, unless it is being changed here', async () => {
		const demo = await signInToDemo();
		demo.world.db.settings.managed = {};
		render(RetentionPage);
		const alerts = await screen.findByLabelText('Days to keep alerts');
		const change = (changes: object) => {
			const { settings } = demo.world.db;
			demo.world.db.settings = { ...settings, retention: { ...settings.retention, ...changes } };
			return shared.settings.refresh();
		};
		await change({ alertDays: 77 });
		await waitFor(() => expect(alerts).toHaveProperty('value', '77'));
		await type('Days to keep alerts', '500');
		await change({ alertDays: 78 });
		expect(alerts).toHaveProperty('value', '500');
		demo.stop();
	});

	it("doesn't save an emptied number as the default", async () => {
		const demo = await signInToDemo();
		demo.world.db.settings = structuredClone({ ...unusual, managed: {} }) as Settings;
		render(StatusPage);
		await type('Days of past incidents', '');
		press('Save status page');
		await screen.findByText('Fill this in.');
		expect(demo.world.db.settings.statusPage.historyDays).toBe(30);
		demo.stop();
	});
});

/** What somebody else saves while a page is open, before the page has heard of it. */
const elsewhere = (demo: Demo, section: Section, changes: object) => {
	const { settings } = demo.world.db;
	demo.world.db.settings = { ...settings, [section]: { ...settings[section], ...changes } };
};

describe('saving over what someone else has just changed', () => {
	it('keeps the private words that both of them added', async () => {
		const demo = await signInToDemo();
		demo.world.db.settings = structuredClone({ ...unusual, managed: {} }) as Settings;
		render(StatusPage);
		const add = async (label: string, word: string) => {
			const box = await screen.findByLabelText(label);
			await fireEvent.input(box, { target: { value: word } });
			await fireEvent.keyDown(box, { key: 'Enter' });
		};
		await add('Words nobody may publish (optional)', 'Red Door');
		await add('Words only people may publish (optional)', 'mine.example');
		elsewhere(demo, 'statusPage', { neverSay: ['Blue Sky', 'Osprey'], privateMatches: ['theirs.example'] });
		press('Save status page');
		await waitFor(() => expect(said()).not.toBe(''));
		expect(demo.world.db.settings.statusPage).toMatchObject({
			neverSay: ['Blue Sky', 'Osprey', 'Red Door'],
			privateMatches: ['theirs.example', 'mine.example']
		});
		// And the form has theirs by now, so the next save doesn't count them as taken out.
		await screen.findByText('Osprey');
		demo.stop();
	});

	it('asks before it deletes anything, whatever the page still showed', async () => {
		const demo = await signInToDemo();
		demo.world.db.settings.managed = {};
		const { retention } = demo.world.db.settings;
		render(ConfirmHost);
		render(RetentionPage);
		await waitFor(async () =>
			expect(await screen.findByLabelText('Days to keep alerts')).toHaveProperty('value', String(retention.alertDays))
		);
		elsewhere(demo, 'retention', { alertDays: 365 });
		const longer = retention.alertDays + 30;
		await type('Days to keep alerts', String(longer));
		press('Save retention');
		const asks = await screen.findByRole('alertdialog');
		expect(asks.textContent).toContain(`Alerts older than ${longer} days are deleted today.`);
		expect(demo.world.db.settings.retention.alertDays).toBe(365);
		within(asks).getByRole('button', { name: 'Cancel' }).click();
		await screen.findByText('Not saved. Nothing was deleted.');
		await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
		expect(demo.world.db.settings.retention.alertDays).toBe(365);
		press('Save retention');
		within(await screen.findByRole('alertdialog'))
			.getByRole('button', { name: 'Delete the older ones' })
			.click();
		await waitFor(() => expect(demo.world.db.settings.retention.alertDays).toBe(longer));
		demo.stop();
	});

	it('asks before the responder may do more than it may now, also when the page showed a wider mode', async () => {
		const demo = await signInToDemo();
		demo.world.db.settings = structuredClone({ ...unusual, managed: {} }) as Settings;
		render(ConfirmHost);
		render(ResponderPage);
		const assist = (await screen.findByRole('radio', { name: /^Assist/ })) as HTMLInputElement;
		elsewhere(demo, 'responder', { mode: 'observe' });
		assist.click();
		(await screen.findByRole('button', { name: 'Switch to assist' })).click();
		const asks = await screen.findByRole('alertdialog');
		expect(demo.world.db.settings.responder.mode).toBe('observe');
		within(asks).getByRole('button', { name: 'Switch to assist' }).click();
		await waitFor(() => expect(demo.world.db.settings.responder.mode).toBe('assist'));
		demo.stop();
	});
});

describe('settings from config files', () => {
	it.each(changes.filter((change, i) => changes.findIndex((c) => c.section === change.section) === i))(
		'can only be looked at: $section',
		async ({ section, page }) => {
			const demo = await signInToDemo();
			demo.world.db.settings.managed = { [section]: true };
			render(page);
			await screen.findByText(`settings.${section}`);
			for (const name of [/^Save/, /^Turn (on|off)/, 'Add a place'])
				for (const button of screen.queryAllByRole('button', { name }))
					expect(button.getAttribute('aria-disabled') ?? String((button as HTMLButtonElement).disabled)).toBe('true');
			expect(screen.queryByRole('switch')).toBeNull();
			demo.stop();
		}
	);
});

it('says where the page shows a word already that nobody may publish', async () => {
	const demo = await signInToDemo();
	render(StatusPage);
	const box = await screen.findByLabelText('Words nobody may publish (optional)');
	expect(screen.queryByText('The page shows some of these already')).toBeNull();
	await fireEvent.input(box, { target: { value: 'home-automation' } });
	await fireEvent.keyDown(box, { key: 'Enter' });
	const notice = (await screen.findByText('The page shows some of these already')).closest('[role], div')!.parentElement!;
	expect(notice.textContent).toContain('“home-automation”, in Home automation');
	demo.stop();
	vi.restoreAllMocks();
});
