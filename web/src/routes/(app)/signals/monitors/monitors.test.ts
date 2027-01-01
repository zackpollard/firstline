import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import { triedAnswers } from '../../../../demo/monitors.ts';
import Runners from '../../responder/runners/+page.svelte';
import Monitors from './+page.svelte';
import MonitorPage from './[id]/+page@(app).svelte';
import Comparing from './comparing/+page@(app).svelte';
import Import from './import/+page@(app).svelte';

const { page } = vi.hoisted(() => ({
	page: { params: {} as Record<string, string>, url: new URL('http://localhost/app/signals/monitors') }
}));
vi.mock('$app/state', () => ({ page }));

type Demo = Awaited<ReturnType<typeof signInToDemo>>;

const button = (name: string | RegExp) => screen.findByRole('button', { name });
async function fromMenu(menu: string, item: string) {
	(await button(menu)).dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
	(await screen.findByRole('menuitem', { name: item })).click();
}
function type(input: HTMLElement, text: string) {
	(input as HTMLInputElement).value = text;
	input.dispatchEvent(new InputEvent('input', { bubbles: true }));
}
const said = (element: HTMLElement) => element.textContent.replaceAll(/\s+/g, ' ').trim();

/** Holds back the answer of a try until the returned function is called, so a test can work while one asks. */
function holdTries(): () => void {
	const asked = fetch;
	let release!: () => void;
	const held = new Promise<void>((resolve) => (release = resolve));
	vi.stubGlobal('fetch', async (input: Request | string, init?: RequestInit) => {
		const url = typeof input === 'string' ? input : input.url;
		if (url.includes('/monitors/try')) await held;
		return asked(input, init);
	});
	return release;
}

describe('monitors', () => {
	let demo: Demo;
	beforeEach(async () => {
		demo = await signInToDemo();
		page.params = {};
		page.url = new URL('http://localhost/app/signals/monitors');
	});
	afterEach(() => {
		cleanup();
		toast.list = [];
		live.stop();
		demo.stop();
	});
	const monitor = (name: string) => demo.world.db.monitors.find((m) => m.name === name)!;
	const checkOf = (name: string) => demo.world.db.checks.find((c) => c.id === monitor(name).checkId)!;
	const open = (name: string) => {
		page.params = { id: monitor(name).id };
		return render(MonitorPage);
	};

	it('links to the plugin from the list and the monitor page', async () => {
		const m = demo.world.db.monitors.find((m) => m.kind === 'app')!;
		m.plugin = 'heating';
		m.paused = true;
		const checkLink = async () => {
			const link = await screen.findByRole('link', { name: 'heating' });
			expect(link.getAttribute('href')).toBe('/app/settings/plugins/heating');
			expect(said(link.parentElement!)).toBe('From heating, which is off');
		};
		render(Monitors);
		await checkLink();
		cleanup();
		open(m.name);
		await checkLink();
	});
	it('are listed under their component, and found by the filter in the address', async () => {
		render(Monitors);
		await waitFor(() => {
			const headings = screen.getAllByRole('rowheader').map(said);
			expect(headings).toContain('Backups 2');
			expect(headings.at(-1)).toMatch(/^Without a component/);
		});
		cleanup();
		page.url = new URL('http://localhost/app/signals/monitors?state=comparing&kind=http');
		render(Monitors);
		await screen.findByRole('link', { name: 'Music website' });
		expect(screen.queryByRole('link', { name: 'DNS resolver' })).toBeNull();
		expect(screen.queryByRole('link', { name: 'Films' })).toBeNull();
	});

	it('are added with a schedule in this time zone, and wait for the first report', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		type(within(dialog).getByLabelText('Name'), 'Nightly export');
		within(dialog)
			.getByRole('radio', { name: /^At set times/ })
			.click();
		type(await within(dialog).findByLabelText('Cron schedule'), '0 3 * *');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(() => expect(within(dialog).getByLabelText('Cron schedule').getAttribute('aria-invalid')).toBe('true'));
		type(within(dialog).getByLabelText('Cron schedule'), '0 3 * * *');
		await within(dialog).findByText(/It fires when a run on its schedule is 1 hour late/);
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();

		const setup = await screen.findByRole('dialog', { name: 'Nightly export: how it reports in' });
		await within(setup).findByText('Copy the address before you close this');
		expect(said(setup)).toContain('Waiting for the first report from Nightly export');
		expect(said(setup)).toContain('0 3 * * * /usr/local/bin/backup');
		const { config, intervalSeconds } = monitor('Nightly export');
		expect(config).toEqual({
			...{ schedule: '0 3 * * *', heartbeatGraceSeconds: 3600 },
			timezone: Intl.DateTimeFormat().resolvedOptions().timeZone
		});
		expect(intervalSeconds).toBe(0);
	});

	it('are checked from a runner that somebody chooses, and not from one that was cut off', async () => {
		demo.world.patch(demo.world.db.runners, 'run_vega', { revokedAt: demo.world.now() });
		render(Monitors);
		await fromMenu('More for Films', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Films' });
		const from = await within(dialog).findByLabelText<HTMLSelectElement>('Check it from');
		expect([...from.options].map((o) => o.text)).toEqual(['Firstline itself', 'atlas', 'juno']);
		from.value = [...from.options].find((o) => o.text === 'juno')!.value;
		from.dispatchEvent(new Event('change', { bubbles: true }));
		await within(dialog).findByText(/has to allow it, with monitors: true and the address/);
		within(dialog).getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(monitor('Films').runnerId).toBe('run_juno'));
	});

	it('ask for the DNS server when a runner looks up the name', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog).getByRole('radio', { name: /^DNS/ }).click();
		const server = () => within(dialog).findByLabelText(/^Ask this DNS server/);
		expect((await server()).closest('details')).toBeTruthy();
		expect(within(dialog).getByText('Ask this DNS server').textContent).toContain('optional');
		type(within(dialog).getByLabelText('Name'), 'Names at home');
		type(within(dialog).getByLabelText('Name to look up'), 'files.home.example');
		const from = within(dialog).getByLabelText<HTMLSelectElement>('Check it from');
		from.value = [...from.options].find((o) => o.text === 'juno')!.value;
		from.dispatchEvent(new Event('change', { bubbles: true }));
		await within(dialog).findByText(/monitors: true and the DNS server in its network list/);
		expect((await server()).closest('details')).toBeNull();
		expect(within(dialog).getByText('Ask this DNS server').textContent).not.toContain('optional');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(async () => expect((await server()).getAttribute('aria-invalid')).toBe('true'));
		expect(dialog.querySelector('details')!.open).toBe(false);
		type(await server(), '10.20.0.53');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(() => expect(monitor('Names at home').config.resolver).toBe('10.20.0.53'));
	});

	it('say when nobody could check, and why', async () => {
		const [reason, why] = ["this system doesn't let Firstline ping", /^Firstline couldn't check Ping to atlas: this system/];
		Object.assign(monitor('Ping to atlas'), { uncheckedSince: demo.world.now(), lastError: reason });
		render(Monitors);
		await fromMenu('More for Ping to atlas', 'Check now');
		await waitFor(() => expect(toast.list.map((t) => [t.tone, t.text])).toEqual([['bad', expect.stringMatching(why)]]));
	});

	it('do not promise a check by a runner that has just refused one', async () => {
		render(Monitors);
		await fromMenu('More for Water meter', 'Check now');
		await waitFor(() =>
			expect(toast.list.map((t) => [t.tone, t.text])).toEqual([
				['bad', expect.stringMatching(/^juno will be asked to check Water meter again\. Last time: juno d/)]
			])
		);
	});

	it('say so when they do not fire for a run that never finishes', async () => {
		const promises = /hear about one that never finishes|has to finish within|doesn't finish within/;
		for (const [ignoreUnfinished, managed, how] of [
			[true, false, 'choose Edit and look under More options'],
			[true, true, 'set ignoreUnfinished: false under its config'],
			[false, false, '']
		] as const) {
			const m = monitor('Search index of Files');
			Object.assign(m, { managed, config: { ...m.config, ignoreUnfinished } });
			const { container } = open('Search index of Files');
			(await button('How it reports in')).click();
			const sheet = said(await screen.findByRole('dialog', { name: 'Search index of Files: how it reports in' }));
			for (const text of [sheet, said(container)]) {
				expect(promises.test(text)).toBe(!ignoreUnfinished);
				expect(text.includes("doesn't finish only shows when the next report is missed")).toBe(ignoreUnfinished);
			}
			expect(sheet.includes("It doesn't fire for a run that never finishes")).toBe(ignoreUnfinished);
			expect(sheet).toContain(how);
			cleanup();
		}
	});

	it('offer to count unfinished runs only where that was ever off', async () => {
		const label = "Fire when a run starts and doesn't finish in time";
		render(Monitors);
		await fromMenu('More for Search index of Files', 'Edit');
		await screen.findByRole('dialog', { name: 'Edit Search index of Files' });
		expect(screen.queryByLabelText(label)).toBeNull();
		cleanup();
		const { config } = monitor('Search index of Files');
		monitor('Search index of Files').config = { ...config, ignoreUnfinished: true };
		render(Monitors);
		await fromMenu('More for Search index of Files', 'Edit');
		(await screen.findByLabelText(label)).click();
		(await button('Save changes')).click();
		await waitFor(() => expect(monitor('Search index of Files').config.ignoreUnfinished).toBe(false));
		cleanup();
		// It turned out to be too strict.
		render(Monitors);
		await fromMenu('More for Search index of Files', 'Edit');
		const again = await screen.findByLabelText<HTMLInputElement>(label);
		expect(again.checked).toBe(true);
		again.click();
		(await button('Save changes')).click();
		await waitFor(() => expect(monitor('Search index of Files').config.ignoreUnfinished).toBe(true));
	});

	it('show what a job said, with the run that failed last open', async () => {
		const { id } = monitor('Backup of the photos database');
		const runs = demo.world.db.monitorRuns[id]!;
		demo.world.db.monitorRuns[id] = runs.slice(6);
		open('Backup of the photos database');
		const list = await screen.findByRole('list', { name: 'Runs of Backup of the photos database' });
		const [failed, before] = within(list).getAllByRole('listitem');
		expect(said(failed!)).toMatch(/Failed .* took 39s, exit code 1/);
		expect(failed!.querySelector('details')!.open).toBe(true);
		expect(said(failed!)).toContain('Connection refused');
		expect(before!.querySelector('details')!.open).toBe(false);
		expect(within(list).getAllByRole('listitem')).toHaveLength(10);
		(await button('Show all 28')).click();
		await waitFor(() => expect(within(list).getAllByRole('listitem')).toHaveLength(28));
	});

	it('say why a report is not expected yet when a site was cut off', async () => {
		open('Mail archive');
		const why = await screen.findByText(/The connection to juno was down when this was due/);
		expect(why.closest('.border-work')).toBeTruthy();
	});

	it('show response times that a keyboard can read', async () => {
		open('Films');
		const slider = await screen.findByRole('slider', { name: 'Time' });
		expect(slider.getAttribute('aria-valuetext')).toMatch(/ms on average, from \d+ ms to \d+ ms/);
		expect(slider.getAttribute('max')).toBe('23');
		expect(screen.getByRole('img', { name: /on average in the last 24 hours/ })).toBeTruthy();
		(await button('Week')).click();
		await waitFor(() => expect(screen.getByRole('slider', { name: 'Time' }).getAttribute('max')).toBe('83'));
		expect(screen.getByRole('img', { name: /on average in the last 7 days/ })).toBeTruthy();
	});

	it('lead back to the list when one is gone', async () => {
		page.params = { id: 'mon_gone' };
		render(MonitorPage);
		await screen.findByText('This monitor is gone');
		expect(screen.getByRole('heading', { level: 1 }).textContent).toContain('Monitor');
		expect(screen.getByRole('link', { name: 'Monitors' })).toBeTruthy();
	});

	it('come in from Healthchecks with their address, except for those left out', async () => {
		page.url = new URL('http://localhost/app/signals/monitors/import?kind=healthchecks');
		render(Import);
		(await button('Show what would come in')).click();
		await waitFor(() => expect(screen.getByLabelText('API key').getAttribute('aria-invalid')).toBe('true'));
		type(screen.getByLabelText('API key'), 'hcw_demo');
		(await button('Show what would come in')).click();
		const bar = await screen.findByRole('region', { name: 'Chosen monitors' });
		// One that can't come in says why, and there's nothing to choose.
		const refused = screen.getByText('Log rotation').closest('tr')!;
		expect(said(refused)).toContain('for systemd (OnCalendar)');
		expect(within(refused).queryByRole('checkbox')).toBeNull();

		const before = demo.world.db.monitors.length;
		const count = Number(/^(\d+) of/.exec(said(bar))![1]);
		// What's paused there is left out until somebody chooses it.
		const restore = screen.getByRole<HTMLInputElement>('checkbox', { name: 'Bring in Restore test' });
		expect(restore.checked).toBe(false);
		expect(said(restore.closest('tbody')!)).toMatch(
			/^These are paused there, and stay out unless you choose them 1 .*switched off/
		);
		// On a phone too, it says what each belongs to.
		const belongs = within(screen.getByText('Dynamic DNS').closest('tr')!).getByText('No component');
		expect(belongs.closest('td')!.className).not.toContain('@max-xl:hidden');
		restore.click();
		await button(`Add ${count + 1} monitors`);
		(await button('Choose none')).click();
		await waitFor(() => expect(said(bar)).toMatch(/^0 of/));
		(await button('Choose all')).click();
		await button(`Add ${count + 1} monitors`);
		screen.getByRole('checkbox', { name: 'Bring in Holiday lights' }).click();
		(await button(`Add ${count} monitors`)).click();
		await screen.findByText(`${count} monitors came in`);
		expect(demo.world.db.monitors).toHaveLength(before + count);
		expect(demo.world.db.monitors.some((m) => m.name === 'Holiday lights')).toBe(false);
		screen.getByText(/Compare the two for a week or two, so that weekly jobs have run too/);
		// It has to be readable on a phone, so it wraps before the button that copies it.
		expect(screen.getByText('https://firstline.harbourlane.example/ping/').className).toContain('whitespace-pre-wrap');
		const { comparing, slug, checkId } = monitor('Restore test');
		expect([comparing, slug]).toEqual([true, 'restore-test']);
		expect(demo.world.db.checks.find((c) => c.id === checkId)!.muted).toBe(true);
		(await button('Set the ping key')).click();
		await screen.findByRole('dialog', { name: 'Ping key' });
	});

	it('come in from the file of Uptime Kuma, and jobs get a new address once', async () => {
		page.url = new URL('http://localhost/app/signals/monitors/import?kind=kuma');
		render(Import);
		(await button('Show what would come in')).click();
		await waitFor(() => expect(screen.getByLabelText('Its file').getAttribute('aria-invalid')).toBe('true'));
		const input = screen.getByLabelText<HTMLInputElement>('Its file');
		const pick = (file: File) => {
			Object.defineProperty(input, 'files', { value: [file], configurable: true });
			input.dispatchEvent(new Event('change', { bubbles: true }));
		};
		pick(Object.defineProperty(new File([], 'kuma.db'), 'size', { value: 5 * 1024 ** 3 }));
		(await button('Show what would come in')).click();
		await screen.findByText(/^It's larger than 4 GB\. .* node -e "new /);
		pick(new File(['SQLite format 3'], 'monitors.db'));
		(await button('Show what would come in')).click();
		(await button(/^Add \d+ monitors/)).click();
		const table = await screen.findByRole('table', { name: 'New addresses' });
		expect(said(table)).toMatch(/Photo thumbnails.*https:\/\/firstline\.harbourlane\.example\/hb\/flhb_/);
		expect(screen.queryByText('Point the jobs here')).toBeNull();
	});

	it('are put to use when they agree with the other tool, and mute its checks', async () => {
		render(Comparing);
		await screen.findByText('2 monitors chosen');
		expect(screen.getAllByRole('rowheader').map(said)).toEqual([
			...['They disagree 1', 'Down here, and nothing heard from there 1', "Can't tell yet 1", 'They agree 2']
		]);
		(await button('Choose none')).click();
		await screen.findByText('0 monitors chosen');
		(await button('Choose all')).click();
		await screen.findByText('5 monitors chosen');
		for (const name of ['DNS resolver', 'Feeds website']) screen.getByRole('checkbox', { name: `Select ${name}` }).click();
		(await button('Use these')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Use 3 monitors?' });
		within(dialog).getByRole('button', { name: 'Use them' }).click();
		await screen.findByText('2 monitors count now.');
		// Nothing has reported here yet, so the old one goes on.
		await screen.findByText('Not used yet: Certificate renewal');
		expect(monitor('Certificate renewal').comparing).toBe(true);
		expect(monitor('Music website').comparing).toBe(false);
		expect(checkOf('Music website').muted).toBe(false);
		expect(demo.world.db.checks.find((c) => c.id === 'chk_music-website')!.muted).toBe(true);
	});

	it('are not said to agree while one is down here and the other tool is silent', async () => {
		demo.world.db.checks = demo.world.db.checks.filter((c) => c.id !== 'chk_dns-resolver');
		demo.world.remove(demo.world.db.monitors, monitor('Feeds website').id);
		render(Monitors);
		await screen.findByText(/1 of them looks different here than in the tool it came from/);
		expect(screen.queryByText(/none of them disagrees/)).toBeNull();
		cleanup();
		render(Comparing);
		const row = await screen.findByRole('rowheader', { name: /^Down here, and nothing heard from there/ });
		expect(said(row)).toContain('1');
		expect(screen.getByRole<HTMLInputElement>('checkbox', { name: 'Select DNS resolver' }).checked).toBe(false);
	});

	it('stay chosen or left out as somebody left them, whatever they say later', async () => {
		render(Comparing);
		const box = (name: string) => screen.getByRole<HTMLInputElement>('checkbox', { name: `Select ${name}` });
		const boxes = () => ['Music website', 'DNS resolver', 'Recipes website'].map((name) => box(name).checked);
		await screen.findByText('2 monitors chosen');
		box('Music website').click();
		box('DNS resolver').click();
		await waitFor(() => expect(boxes()).toEqual([false, true, true]));

		const since = new Date(Date.now() - 3_600_000).toISOString();
		for (const [name, state] of [
			['Music website', 'firing'],
			['DNS resolver', 'ok'],
			['Recipes website', 'firing']
		] as const)
			demo.world.patch(demo.world.db.checks, monitor(name).checkId, { state, stateSince: since });
		// The page loads again five seconds after the last time at the soonest.
		const now = Date.now;
		vi.spyOn(Date, 'now').mockImplementation(() => now() + 5_000);
		demo.world.publish('check.changed');
		await waitFor(() => expect(said(box('Music website').closest('tbody')!)).toMatch(/^They disagree 2/));
		// Nobody touched the last one, so it goes by what it says.
		expect(boxes()).toEqual([false, true, false]);
		await screen.findByText('1 monitor chosen');
	});

	it('say which of them never show on the status page or open an incident', async () => {
		render(Comparing);
		await screen.findByText('2 monitors chosen');
		for (const name of ['Feeds website', 'Certificate renewal']) screen.getByRole('checkbox', { name: `Select ${name}` }).click();
		await screen.findByText('4 monitors chosen');
		(await button('Use these')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Use 4 monitors?' });
		await within(dialog).findByText(/^From now on 2 of them open incidents and count for their components/);
		expect(within(dialog).getAllByRole('listitem').map(said)).toEqual([
			'Feeds website No component yet. Incidents open, but nothing shows on the status page.',
			'Certificate renewal Set to have no impact, so no incident opens.'
		]);
	});

	it('say what was found last when nobody can check any more', async () => {
		Object.assign(monitor('Printer'), {
			uncheckedSince: demo.world.now(),
			lastError: "juno isn't connected, so nothing checks this"
		});
		open('Printer');
		const notice = (await screen.findByText('It was down when it was last checked')).closest('.border-bad')!;
		expect(said(notice as HTMLElement)).toContain(
			"no answer to a ping within 10s. juno isn't connected, so nothing checks this."
		);
		expect(screen.queryByText('The last check failed')).toBeNull();
	});

	it("say what failed once while a runner's connection has only just broken", async () => {
		monitor('Printer').uncheckedSince = demo.world.now();
		open('Printer');
		const notice = (await screen.findByText('The last check failed')).closest<HTMLElement>('.border-bad')!;
		expect(said(notice).match(/no answer to a ping/g)).toHaveLength(1);
	});

	it('do not claim to fire when one failure is not enough', async () => {
		Object.assign(monitor('Search index of Files'), { failures: 1, failuresToFire: 2, lastError: 'job reported a failure' });
		open('Search index of Files');
		await screen.findByText('The last run went wrong');
		await screen.findByText(/That was once, and it fires at 2/);
		expect(screen.queryByText('Why it fires')).toBeNull();
	});

	it('go on saying why they fire while a site was cut off', async () => {
		Object.assign(monitor('Mail archive'), { lastError: 'the job ended with exit code 3' });
		Object.assign(checkOf('Mail archive'), { state: 'firing', summary: 'the job ended with exit code 3' });
		open('Mail archive');
		const why = await screen.findByText('Why it fires');
		expect(why.closest('.border-bad')).toBeTruthy();
	});

	it('explain the ping key for a job that has no address of its own', async () => {
		for (const managed of [false, true]) {
			Object.assign(monitor('Search index of Files'), { tokenHint: '', slug: 'search-index', managed });
			open('Search index of Files');
			(await button('How it reports in')).click();
			const sheet = await screen.findByRole('dialog', { name: 'Search index of Files: how it reports in' });
			const text = said(sheet);
			expect(text).toContain('It reports with the ping key');
			expect(text).toMatch(/\/usr\/local\/bin\/backup; curl .*\/ping\/YOUR-PING-KEY\/search-index'\/\$\?/);
			expect(text).not.toMatch(/YOUR-ADDRESS|only shown once|config files/);
			cleanup();
		}
		// It had an address before it moved to a file, where the slug is enough.
		Object.assign(monitor('Search index of Files'), { tokenHint: '…m2Wd' });
		open('Search index of Files');
		(await button('How it reports in')).click();
		const text = said(await screen.findByRole('dialog', { name: 'Search index of Files: how it reports in' }));
		expect(text).toContain('It also has an address of its own, which ends in …m2Wd.');
		expect(text).toContain('/ping/YOUR-PING-KEY/search-index');
		expect(text).not.toMatch(/YOUR-ADDRESS|config files/);
		cleanup();
		// One that never had an address loses nothing, so nobody is asked.
		Object.assign(monitor('Search index of Files'), { tokenHint: '', managed: false });
		render(Monitors);
		await fromMenu('More for Search index of Files', 'Give it an address');
		await screen.findByText('Copy the address before you close this');
	});

	it('says nothing about an old failure once it is off', async () => {
		Object.assign(monitor('Wiki'), { enabled: false, lastError: 'no such host' });
		open('Wiki');
		await screen.findByText('Nobody watches this until you turn it on again.');
		expect(screen.queryByText(/no such host/)).toBeNull();
	});

	it('are written as a config file', async () => {
		render(Monitors);
		await fromMenu('More for Films', 'Show as config file');
		const dialog = await screen.findByRole('dialog', { name: 'Films as a config file' });
		await waitFor(() => expect(dialog.textContent).toContain('url: https://films.harbourlane.example/'));
		expect(dialog.textContent).not.toContain('Router');
	});

	it('get a ping key that is shown once', async () => {
		render(Monitors);
		await fromMenu('More for monitors', 'Ping key');
		const dialog = await screen.findByRole('dialog', { name: 'Ping key' });
		(await within(dialog).findByRole('button', { name: 'Make a key' })).click();
		await within(dialog).findByText(/Copy it now/);
		expect(dialog.textContent).toMatch(/\/ping\/flpk_\w+\/nightly-backup/);
		expect(await within(dialog).findByRole('button', { name: 'Replace it' })).toBeTruthy();
	});

	it('are named before the runner that checks them is cut off', async () => {
		render(ConfirmHost);
		render(Runners);
		await fromMenu('More for juno', 'Cut off');
		const dialog = await screen.findByRole('alertdialog', { name: 'Cut off juno for good?' });
		expect(said(dialog)).toContain('2 monitors check from there.');
	});

	it('adds an app report with a request, what to read, and a try before saving', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		// It starts at ten minutes, says when it fires, and has no runner of its own.
		expect((await within(dialog).findByLabelText<HTMLInputElement>('Look every')).value).toBe('10');
		expect(within(dialog).getByLabelText<HTMLSelectElement>('Unit').value).toBe('60');
		await within(dialog).findByText(
			"It asks every 10 minutes. A problem counts once two answers in a row have it. If the app doesn't answer, it fires after 2 failures in a row, so 10 minutes after the first."
		);
		expect(within(dialog).queryByLabelText('Check it from')).toBeNull();
		// Below Try it: what it does, and where the app's answer can be seen.
		expect(said(within(dialog).getByText(/Sends the request once and saves nothing/))).toContain(
			'To see what the app answers, set What comes back to Up to 4 KiB of text in the request and try it under Responder, Tools.'
		);
		expect(within(dialog).getByRole('link', { name: 'Responder, Tools' }).getAttribute('href')).toBe('/app/responder/tools');
		// The requests a monitor can use are offered; one with the class write is not.
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		expect([...request.options].map((o) => o.textContent)).toEqual([
			'Choose a request',
			'queue-length',
			'deployment-status',
			'photos-jobs',
			'photos-status',
			'mail-sign-ins (operate)',
			'heating-status'
		]);
		type(within(dialog).getByLabelText('Name'), 'Photos status tried');
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		type(within(dialog).getByLabelText(/^Where the list is/), 'issues');
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		within(within(dialog).getByText('Only these entries').closest('fieldset')!)
			.getByRole('button', { name: 'Add field' })
			.click();
		type(await within(dialog).findByLabelText('Field 1'), 'severity');
		type(within(dialog).getByLabelText('Values 1'), 'warning, error');
		// Try it answers with what the app said, in a status of its own.
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		const said4 = await within(dialog).findByText('It looked at 4 entries and 3 are problems.');
		const status = said4.closest('[role="status"]')!;
		expect(
			within(status as HTMLElement)
				.getAllByRole('listitem')
				.map(said)
		).toEqual(['Storage for originals is almost full', "The map tiles can't be reached", 'One import is waiting for a worker']);
		// Changing a field takes the old result away.
		type(within(dialog).getByLabelText(/^Where the list is/), 'data');
		await waitFor(() => expect(within(dialog).queryByText(/^It looked at/)).toBeNull());
		type(within(dialog).getByLabelText(/^Where the list is/), 'issues');
		// Saving sends what this kind has, and no runner.
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(() => {
			const made = demo.world.db.monitors.find((m) => m.name === 'Photos status tried')!;
			expect(made.kind).toBe('app');
			expect(made.config).toEqual({
				request: 'photos-status',
				read: { list: 'issues', text: ['message'], only: { severity: ['warning', 'error'] } }
			});
			expect(made.runnerId).toBeNull();
			expect(made.intervalSeconds).toBe(600);
			expect(made.failuresToFire).toBe(2);
		});
	});

	it('tries an app report whose answer names the same text twice', async () => {
		// An app may name the same text twice, with different ids: the list is keyed by place, not text.
		demo.world.db.catalog.requests.push({
			...demo.world.db.catalog.requests.find((r) => r.name === 'photos-status')!,
			name: 'photos-status-twice'
		});
		triedAnswers['photos-status-twice'] = {
			latencyMs: 42,
			report: {
				entries: 2,
				leftOut: 0,
				unread: 0,
				problems: [{ text: 'Storage for originals is almost full' }, { text: 'Storage for originals is almost full' }]
			}
		};
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status-twice' });
		request.value = 'photos-status-twice';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		const said2 = await within(dialog).findByText('It looked at 2 entries and 2 are problems.');
		const status = said2.closest('[role="status"]')!;
		expect(
			within(status as HTMLElement)
				.getAllByRole('listitem')
				.map(said)
		).toEqual(['Storage for originals is almost full', 'Storage for originals is almost full']);
	});

	it('says when a try read a list in part', async () => {
		// The first 500 entries are read; the ones beyond them weren't looked at, and the try says so.
		demo.world.db.catalog.requests.push({
			...demo.world.db.catalog.requests.find((r) => r.name === 'photos-status')!,
			name: 'photos-status-long'
		});
		triedAnswers['photos-status-long'] = {
			latencyMs: 42,
			report: { entries: 500, leftOut: 0, unread: 700, problems: [] }
		};
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status-long' });
		request.value = 'photos-status-long';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(dialog).findByText('It looked at 500 entries and none is a problem.');
		await within(dialog).findByText("700 more entries weren't looked at. It reads the first 500.");
	});

	it('keeps the result of a try while the form is still what was tried', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		type(within(dialog).getByLabelText(/^Where the list is/), 'issues');
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(dialog).findByText('It looked at 4 entries and 3 are problems.');
		// Leaving a field with Tab, without typing, changes nothing: the result stays.
		await fireEvent.focus(text);
		await fireEvent.blur(text);
		await waitFor(() => expect(within(dialog).getByText('It looked at 4 entries and 3 are problems.')).toBeTruthy());
		// Changing a field takes it away, and going back to what was tried brings it back.
		type(within(dialog).getByLabelText(/^Where the list is/), 'data');
		await waitFor(() => expect(within(dialog).queryByText(/^It looked at/)).toBeNull());
		type(within(dialog).getByLabelText(/^Where the list is/), 'issues');
		await within(dialog).findByText('It looked at 4 entries and 3 are problems.');
	});

	it('says the limits of Look every for an app report', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		// A website has no such help.
		within(dialog)
			.getByRole('radio', { name: /^Website/ })
			.click();
		expect(within(dialog).queryByText('At least 5 minutes, at most 31 days.')).toBeNull();
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		await within(dialog).findByText('At least 5 minutes, at most 31 days.');
	});

	it('says when the list of requests could not be loaded', async () => {
		// The catalog answers 500.
		const asked = fetch;
		vi.stubGlobal('fetch', async (input: Request | string, init?: RequestInit) => {
			const url = typeof input === 'string' ? input : input.url;
			if (url.includes('/api/v1/requests'))
				return new Response(JSON.stringify({ detail: 'the catalog is away' }), {
					status: 500,
					headers: { 'content-type': 'application/json' }
				});
			return asked(input, init);
		});
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		// The field says so, instead of offering an empty list without a word.
		await within(dialog).findByText(/The requests couldn't be loaded/);
		await within(dialog).findByText(/The catalog is away/);
	});

	it('keeps the place of a try result there before the result is', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		// The place the result appears is there before the result is, so a screen reader announces it.
		const status = within(dialog)
			.getByRole('button', { name: 'Try it' })
			.parentElement!.querySelector<HTMLElement>('[role="status"]');
		expect(status).not.toBeNull();
		expect(status!.textContent?.trim()).toBe('');
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(status!).findByText('It looked at 4 entries and 3 are problems.');
	});

	it('sets when it fires by the kind, unless somebody picked one themselves', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		// A component, so the impact field shows.
		(await within(dialog).findByLabelText(/^Belongs to/)).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^Photos/i }));
		const impact = () => within(dialog).getByLabelText<HTMLSelectElement>('When it fires');
		// An app report counts as degraded; any other kind goes back to an outage.
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		await waitFor(() => expect(impact().value).toBe('degraded'));
		within(dialog)
			.getByRole('radio', { name: /^Website/ })
			.click();
		await waitFor(() => expect(impact().value).toBe('outage'));
		// Somebody picks one themselves, and changing the kind leaves it alone.
		impact().value = 'none';
		impact().dispatchEvent(new Event('change', { bubbles: true }));
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		await waitFor(() => expect(impact().value).toBe('none'));
	});

	it("says it didn't work when a try could not be asked or gave no answer", async () => {
		// A request whose runner is away can't be asked.
		demo.world.db.catalog.requests.find((r) => r.name === 'photos-status')!.runner = 'vega';
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(dialog).findByText(/^It didn't work: vega is offline/);
		// A request the demo has no answer for answers 404.
		request.value = 'queue-length';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(dialog).findByText("It didn't work: it answered HTTP 404.");
	});

	it("gives an app report's failures their own help", async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		// A website keeps the old words, in the main flow.
		within(dialog)
			.getByRole('radio', { name: /^Website/ })
			.click();
		expect(await within(dialog).findByText('In a row. More than one ignores a single lost packet.')).toBeTruthy();
		// An app report keeps its failures under More options, with their own words.
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		await waitFor(() => expect(within(dialog).queryByText('In a row. More than one ignores a single lost packet.')).toBeNull());
		within(dialog).getByText('More options').click();
		expect(
			await within(dialog).findByText("How many times in a row the app may fail to answer. Its problems don't wait for this.")
		).toBeTruthy();
	});

	it('says where requests are kept when none can back an app report', async () => {
		for (const request of demo.world.db.catalog.requests) request.class = 'write';
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		await within(dialog).findByText(/An app report sends a request that's saved/);
		const link = within(dialog).getByRole('link', { name: 'here' });
		expect(link.getAttribute('href')).toBe('/app/responder/tools');
		expect(within(dialog).queryByLabelText(/^Request to send/)).toBeNull();
	});

	it('tries an app report under its own name from the edit form', async () => {
		render(Monitors);
		await fromMenu('More for Photos library', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Photos library' });
		await within(dialog).findByLabelText(/^Request to send/);
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		// The demo looks at no names when trying, as the server does.
		await within(dialog).findByText('It looked at 4 entries and 3 are problems.');
		expect(within(dialog).queryByText(/already used by another monitor/)).toBeNull();
	});

	it('keeps a saved request that no longer can be used, and says so', async () => {
		demo.world.db.catalog.requests.find((r) => r.name === 'photos-status')!.class = 'write';
		render(Monitors);
		await fromMenu('More for Photos library', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Photos library' });
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await waitFor(() =>
			expect([...request.options].map((o) => o.textContent)).toContain("photos-status, which it can't use any more")
		);
		expect(request.value).toBe('photos-status');
	});

	it('saves an app report unchanged as it was made', async () => {
		render(Monitors);
		await fromMenu('More for Photos library', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Photos library' });
		await within(dialog).findByLabelText(/^Request to send/);
		within(dialog).getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit Photos library' })).toBeNull());
		const made = monitor('Photos library');
		expect(made.config).toEqual({
			request: 'photos-status',
			read: { list: 'issues', text: ['message'], only: { severity: ['warning', 'error'] }, id: ['id'], link: 'wiki' },
			help: 'Free space on atlas, or move the originals to the pool.\n\nThe [storage page](https://photos.harbourlane.example/admin/storage) shows what is left.'
		});
		expect(made.intervalSeconds).toBe(600);
		expect(made.timeoutSeconds).toBe(30);
	});

	it('saves an app report unchanged when a filter value has a comma or is only spaces', async () => {
		// The server counts values exactly: one with a comma in it is one value, and one of spaces counts too.
		const library = monitor('Photos library');
		library.config.read = {
			...library.config.read!,
			only: { severity: ['warning', 'error'], note: ['disk, full'], level: [' '] }
		};
		render(Monitors);
		await fromMenu('More for Photos library', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Photos library' });
		await within(dialog).findByLabelText(/^Request to send/);
		within(dialog).getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Edit Photos library' })).toBeNull());
		expect(monitor('Photos library').config.read?.only).toEqual({
			severity: ['warning', 'error'],
			note: ['disk, full'],
			level: [' ']
		});
	});

	it('opens the fold for an error on a field behind it', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		type(within(dialog).getByLabelText('Name'), 'Photos status tried');
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		// An answer that can't be read is set under More options, and the fold is closed again.
		within(dialog).getByText('More options').click();
		const status = within(dialog).getByLabelText(/^Answers that can be read/);
		await fireEvent.input(status, { target: { value: 'abc' } });
		await fireEvent.keyDown(status, { key: 'Enter' });
		within(dialog).getByText('More options').click();
		expect(dialog.querySelector('details')!.open).toBe(false);
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(dialog).findByText(/expected a status code or range such as 200-299/i);
		await waitFor(() => expect(dialog.querySelector('details')!.open).toBe(true));
		expect(
			within(dialog)
				.getByLabelText(/^Answers that can be read/)
				.getAttribute('aria-invalid')
		).toBe('true');
		// The focus moves to the field that's wrong, though it was behind the closed fold.
		await waitFor(() => expect(document.activeElement).toBe(within(dialog).getByLabelText(/^Answers that can be read/)));
	});

	it('puts a read error on its own field and moves the focus there', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		// No text to show: the try refuses it on that field, not on the read as a whole.
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		const text = await within(dialog).findByLabelText(/^Text to show/);
		await waitFor(() => expect(text.getAttribute('aria-invalid')).toBe('true'));
		await waitFor(() => expect(document.activeElement).toBe(text));
	});

	it('a late answer of a try changes nothing once the form moved on', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		// The try's answer is held back, as a slow app would hold it.
		const release = holdTries();
		const tried = within(dialog).getByRole('button', { name: 'Try it' });
		tried.click();
		await waitFor(() => expect(tried.getAttribute('aria-busy')).toBe('true'));
		// While it asks, somebody fills the text in and saves without a name: the save is refused on Name.
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		const name = within(dialog).getByLabelText('Name');
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBe('true'));
		// The late answer must not take the save's mark away, mark a field that's filled by now, or move the focus.
		release();
		await waitFor(() => expect(tried.getAttribute('aria-busy')).toBe('false'));
		expect(name.getAttribute('aria-invalid')).toBe('true');
		expect(text.getAttribute('aria-invalid')).toBeNull();
		expect(within(dialog).queryByText(/^It didn't work/)).toBeNull();
		expect(document.activeElement).toBe(name);
	});

	it('a late answer of a try changes nothing once a save has started', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		// The try's answer is held back, and nothing in the form changes while it asks.
		const release = holdTries();
		const tried = within(dialog).getByRole('button', { name: 'Try it' });
		tried.click();
		await waitFor(() => expect(tried.getAttribute('aria-busy')).toBe('true'));
		// A save starts and is refused on the name, which is still empty.
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		const name = within(dialog).getByLabelText('Name');
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBe('true'));
		// Though the form is unchanged, the late answer must not show now that a save has started.
		release();
		await waitFor(() => expect(tried.getAttribute('aria-busy')).toBe('false'));
		expect(within(dialog).queryByText(/^It looked at/)).toBeNull();
		expect(name.getAttribute('aria-invalid')).toBe('true');
	});

	it("judges a try's marks against that try, not against the last save", async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		// A save without a name is refused on Name.
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		const name = within(dialog).getByLabelText('Name');
		await waitFor(() => expect(name.getAttribute('aria-invalid')).toBe('true'));
		// The name is filled in, and the list set to a path with an empty name in it.
		type(name, 'Photos status tried');
		type(within(dialog).getByLabelText(/^Where the list is/), 'a..b');
		// The try is refused on the list. Its mark is judged against what the try sent, so it shows.
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		const list = within(dialog).getByLabelText(/^Where the list is/);
		await waitFor(() => expect(list.getAttribute('aria-invalid')).toBe('true'));
		await within(dialog).findByText(/the path "a..b" has an empty name/i);
		await waitFor(() => expect(document.activeElement).toBe(list));
	});

	it("a try's mark goes away once its field is put right", async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		// No text to show: the try is refused on that field.
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		const text = await within(dialog).findByLabelText(/^Text to show/);
		await waitFor(() => expect(text.getAttribute('aria-invalid')).toBe('true'));
		// Once the field is put right, the mark goes away: it was about what the try sent.
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		await waitFor(() => expect(text.getAttribute('aria-invalid')).toBeNull());
	});

	it('refuses the same field twice under Only these entries', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		type(within(dialog).getByLabelText('Name'), 'Photos status tried');
		// Two rows with the same field: the last one would win silently.
		within(within(dialog).getByText('Only these entries').closest('fieldset')!)
			.getByRole('button', { name: 'Add field' })
			.click();
		type(await within(dialog).findByLabelText('Field 1'), 'type');
		type(within(dialog).getByLabelText('Values 1'), 'warning');
		within(within(dialog).getByText('Only these entries').closest('fieldset')!)
			.getByRole('button', { name: 'Add field' })
			.click();
		type(await within(dialog).findByLabelText('Field 2'), 'type');
		type(within(dialog).getByLabelText('Values 2'), 'error');
		// The save is refused at the field, and says how to put it right. Nothing is saved.
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		const group = within(dialog).getByText('Only these entries').closest('fieldset')!;
		await within(group).findByText('type is there twice. Put its values in one row, with commas.');
		expect(demo.world.db.monitors.find((m) => m.name === 'Photos status tried')).toBeUndefined();
		// Put right, the mark goes away and the save goes through with both values in their own rows.
		type(within(dialog).getByLabelText('Field 2'), 'severity');
		await waitFor(() => expect(within(group).queryByText(/is there twice/)).toBeNull());
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(() => {
			const made = demo.world.db.monitors.find((m) => m.name === 'Photos status tried')!;
			expect(made.config.read?.only).toEqual({ type: ['warning'], severity: ['error'] });
		});
	});

	it('keeps Except these entries with the other options, and refuses a row there that would silently not count', async () => {
		render(Monitors);
		await fromMenu('More for Photos library', 'Edit');
		const dialog = await screen.findByRole('dialog', { name: 'Edit Photos library' });
		await within(dialog).findByLabelText(/^Request to send/);
		const group = within(dialog).getByText('Except these entries').closest('fieldset')!;
		within(group).getByRole('button', { name: 'Add field' }).click();
		type(await within(group).findByLabelText('Field 1'), 'disks.id');
		within(dialog).getByRole('button', { name: 'Save changes' }).click();
		await within(group).findByText("disks.id has no values. Say which ones don't count, or remove the row.");
		expect(monitor('Photos library').config.read).not.toHaveProperty('except');
		type(within(group).getByLabelText('Values 1'), '@any');
		within(dialog).getByRole('button', { name: 'Save changes' }).click();
		await waitFor(() => expect(monitor('Photos library').config.read?.except).toEqual({ 'disks.id': ['@any'] }));
		expect(monitor('Photos library').config.read?.only).toEqual({ severity: ['warning', 'error'] });
	});

	it('refuses a row under Only these entries that would silently not count', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		type(within(dialog).getByLabelText('Name'), 'Photos filtered');
		const group = within(dialog).getByText('Only these entries').closest('fieldset')!;
		// A field without values: every entry would count, although a restriction is on the screen.
		within(within(dialog).getByText('Only these entries').closest('fieldset')!)
			.getByRole('button', { name: 'Add field' })
			.click();
		type(await within(dialog).findByLabelText('Field 1'), 'severity');
		type(within(dialog).getByLabelText('Values 1'), ' , ');
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		await within(group).findByText('severity has no values. Say which ones count, or remove the row.');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await within(group).findByText('severity has no values. Say which ones count, or remove the row.');
		// Values without a field.
		type(within(dialog).getByLabelText('Field 1'), '');
		type(within(dialog).getByLabelText('Values 1'), 'error');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await within(group).findByText('One row has values and no field. Name the field, or remove the row.');
		expect(demo.world.db.monitors.find((m) => m.name === 'Photos filtered')).toBeUndefined();
		// An empty row says nothing, so it's in nobody's way.
		type(within(dialog).getByLabelText('Values 1'), '');
		within(dialog).getByRole('button', { name: 'Add monitor' }).click();
		await waitFor(() => expect(demo.world.db.monitors.find((m) => m.name === 'Photos filtered')).toBeTruthy());
	});

	it('says that a request which operates the app goes out without asking', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'mail-sign-ins (operate)' });
		const pick = (name: string) => {
			request.value = name;
			request.dispatchEvent(new Event('change', { bubbles: true }));
		};
		pick('photos-status');
		await waitFor(() => expect(request.value).toBe('photos-status'));
		expect(within(dialog).queryByText(/This one can change the app/)).toBeNull();
		pick('mail-sign-ins');
		await within(dialog).findByText(/This one can change the app\. .* without asking anybody\./);
		// Following the way to the requests leaves what's typed here alone.
		expect(within(dialog).getByRole('link', { name: 'Responder, Tools' }).getAttribute('target')).toBe('_blank');
	});

	it('gives an error on Only these entries the focus and marks the group', async () => {
		render(Monitors);
		(await button('Add a monitor')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a monitor' });
		within(dialog)
			.getByRole('radio', { name: /^App report/ })
			.click();
		const request = await within(dialog).findByLabelText<HTMLSelectElement>(/^Request to send/);
		await within(dialog).findByRole('option', { name: 'photos-status' });
		request.value = 'photos-status';
		request.dispatchEvent(new Event('change', { bubbles: true }));
		const text = within(dialog).getByLabelText(/^Text to show/);
		await fireEvent.input(text, { target: { value: 'message' } });
		await fireEvent.keyDown(text, { key: 'Enter' });
		// A field name that isn't a path: the try is refused on Only these entries.
		within(within(dialog).getByText('Only these entries').closest('fieldset')!)
			.getByRole('button', { name: 'Add field' })
			.click();
		type(await within(dialog).findByLabelText('Field 1'), 'a..b');
		type(within(dialog).getByLabelText('Values 1'), 'x');
		within(dialog).getByRole('button', { name: 'Try it' }).click();
		const group = within(dialog).getByText('Only these entries').closest('fieldset')!;
		await within(group).findByText(/the path "a..b" has an empty name/i);
		// The group is marked, and the focus goes to its first control, as for any other field.
		await waitFor(() => expect(group.getAttribute('data-invalid')).toBe('true'));
		await waitFor(() => expect(document.activeElement).toBe(within(group).getByLabelText('Field 1')));
	});

	it('lists the problems an app report says, with their state, and mutes them', async () => {
		open('Photos library');
		const section = await screen.findByRole('region', { name: 'Problems' });
		// What to do about it comes first, in the words the report was given.
		await within(section).findByText('What to do about it');
		expect(said(section)).toContain('Free space on atlas, or move the originals to the pool.');
		const list = await within(section).findByRole('list', { name: 'Problems of Photos library' });
		const rows = within(list).getAllByRole('listitem');
		expect(rows).toHaveLength(3);
		// The first counts and fires, and links to its check and to what the app says.
		expect(said(rows[0]!)).toContain('Storage for originals is almost full');
		expect(said(rows[0]!)).toContain('Firing');
		expect(said(rows[0]!)).toContain('First seen');
		// The link names the problem too, in hidden text, so a screen reader knows which one is meant.
		const itsCheck = within(rows[0]!).getByRole('link', { name: 'Its check Storage for originals is almost full' });
		expect(itsCheck.getAttribute('href')).toBe(
			`/app/signals/checks?${new URLSearchParams({ source: 'src_builtin', search: 'Photos library – Storage for originals is almost full' })}`
		);
		const readMore = within(rows[0]!).getByRole('link', { name: 'Read more Storage for originals is almost full' });
		expect(readMore.getAttribute('href')).toBe('https://photos.harbourlane.example/admin/storage');
		expect(readMore.getAttribute('target')).toBe('_blank');
		expect(readMore.getAttribute('rel')).toBe('noopener noreferrer');
		// A muted one says so, and isn't red.
		expect(said(rows[1]!)).toContain("The map tiles can't be reached");
		expect(within(rows[1]!).getByText('Muted')).toBeTruthy();
		expect(within(rows[1]!).queryByText('Firing')).toBeNull();
		// One that doesn't count yet says when it will.
		expect(said(rows[2]!)).toContain('One import is waiting for a worker');
		expect(said(rows[2]!)).toContain("Seen once. It counts if it's there next time too.");
		expect(within(rows[2]!).queryByRole('link', { name: 'Its check' })).toBeNull();
		// Those that are over are in a closed fold.
		const fold = section.querySelector('details')!;
		expect(fold.open).toBe(false);
		expect(said(fold)).toContain('2 are over');
		expect(said(fold)).toContain('A duplicate was found in the library');
		expect(said(fold)).toContain('The faces database was rebuilding');
		// Muting and unmuting, the way the checks page does it. patch replaces the check, so find it afresh,
		// and a button ignores presses while its own work runs, so wait for it to settle before pressing.
		const counted = () => demo.world.db.checks.find((c) => c.externalKey === 'mon_photos-library:problem:9f2c4a71e0b3d585')!;
		const rowOf = () => screen.getByRole('link', { name: /^Its check Storage/ }).closest('li')!;
		const settle = async (name: string | RegExp) => {
			const button = await within(rowOf()).findByRole('button', { name });
			await waitFor(() => expect(button.getAttribute('aria-busy')).toBe('false'));
			return button;
		};
		expect(counted().muted).toBe(false);
		// The button names the problem too, in hidden text.
		expect(within(rowOf()).getByRole('button', { name: 'Mute Storage for originals is almost full' })).toBeTruthy();
		(await settle(/^Mute/)).click();
		await waitFor(() => expect(counted().muted).toBe(true));
		await within(rowOf()).findByText('Muted');
		(await settle(/^Unmute/)).click();
		await waitFor(() => expect(counted().muted).toBe(false));
		await settle(/^Mute/);
	});

	it('says a problem that came back counts next time too, rather than showing a green ok', async () => {
		// A problem that was over and is named again: its check is still ok until the second answer.
		const row = demo.world.db.appProblems['mon_photos-library']!.find((p) => p.text === 'The faces database was rebuilding')!;
		row.overSince = null;
		row.lastSeenAt = demo.world.now();
		open('Photos library');
		const section = await screen.findByRole('region', { name: 'Problems' });
		const item = (await within(section).findByRole('link', { name: /^Its check The faces database/ })).closest('li')!;
		expect(said(item)).toContain("Seen once. It counts if it's there next time too.");
		expect(within(item).queryByText('OK')).toBeNull();
	});

	it('says what a switched-off app report last answered, not that nothing is wrong', async () => {
		// Nobody watches a monitor that's off, so what's listed is what it last answered.
		Object.assign(monitor('Mail sign-ins'), { enabled: false });
		open('Mail sign-ins');
		const empty = await screen.findByRole('region', { name: 'Problems' });
		await within(empty).findByText('It named no problems when it last answered.');
		expect(within(empty).queryByText('The app says nothing is wrong.')).toBeNull();
		cleanup();
		// With problems to show, the note says when they were last answered.
		Object.assign(monitor('Photos library'), { enabled: false });
		open('Photos library');
		const listed = await screen.findByRole('region', { name: 'Problems' });
		await within(listed).findByText('It said this when it last answered:');
		await within(listed).findByRole('link', { name: /^Its check Storage/ });
	});

	it('says the app says nothing is wrong when its answer has no problems', async () => {
		open('Mail sign-ins');
		const section = await screen.findByRole('region', { name: 'Problems' });
		await within(section).findByText('The app says nothing is wrong.');
		// What to do about it only shows when there's a problem that isn't over.
		expect(within(section).queryByText('What to do about it')).toBeNull();
		expect(said(section)).not.toContain('Sign in at the provider');
		expect(section.querySelector('details')).toBeNull();
	});

	it('says what the app last answered when the last ask failed, because silence is not a recovery', async () => {
		// Answered before, now failing, nothing to show: the last good answer named no problems.
		Object.assign(monitor('Mail sign-ins'), { lastError: "it didn't answer within 300 seconds" });
		open('Mail sign-ins');
		const empty = await screen.findByRole('region', { name: 'Problems' });
		await within(empty).findByText('It named no problems when it last answered.');
		expect(within(empty).queryByText('The app says nothing is wrong.')).toBeNull();
		expect(within(empty).queryByText(/It said this when it last answered/)).toBeNull();
		cleanup();
		// Never answered at all.
		Object.assign(monitor('Mail sign-ins'), { lastOkAt: null });
		open('Mail sign-ins');
		await within(await screen.findByRole('region', { name: 'Problems' })).findByText("It hasn't answered yet.");
		cleanup();
		// Failing with problems to show: the note ends with a colon, above the list.
		Object.assign(monitor('Photos library'), { lastError: 'nobody could ask: atlas is offline' });
		open('Photos library');
		const listed = await screen.findByRole('region', { name: 'Problems' });
		await within(listed).findByText('It said this when it last answered:');
		expect(within(listed).getByRole('link', { name: /^Its check Storage/ })).toBeTruthy();
	});

	it('says it has not been asked yet before anybody asked', async () => {
		Object.assign(monitor('Mail sign-ins'), { lastRunAt: null, lastOkAt: null });
		open('Mail sign-ins');
		const section = await screen.findByRole('region', { name: 'Problems' });
		const said = await within(section).findByText("It hasn't been asked yet.");
		expect(within(section).queryByText('The app says nothing is wrong.')).toBeNull();
		// No tone: no ok glyph beside it.
		expect(said.closest('p')!.querySelector('svg')).toBeNull();
	});

	it('says in its header what an app report named when it last answered', async () => {
		open('Photos library');
		// The chip says the app answered, not that a check went ok; the line counts what it named, muted ones included.
		await screen.findByText('Answers');
		await screen.findByText(/Last asked .*and it named 3 problems\./);
		cleanup();
		open('Mail sign-ins');
		await screen.findByText('Answers');
		await screen.findByText(/Last asked .*and it named none\./);
	});

	it('counts the row that says how much was left out as at least, not as a problem', async () => {
		const now = demo.world.now();
		demo.world.db.appProblems['mon_photos-library']!.push({
			key: 'more',
			checkId: null,
			text: '2 more problems than the 3 shown',
			link: '',
			firstSeenAt: now,
			lastSeenAt: now,
			overSince: null
		});
		open('Photos library');
		// The header counts the problems, not the row that says how many more there were.
		await screen.findByText(/Last asked .*and it named at least 3 problems\./);
	});

	it('names no problem when only entries were left unread', async () => {
		const now = demo.world.now();
		const text = "1 entry wasn't looked at";
		demo.world.db.appProblems['mon_mail-sign-ins'] = [
			{ key: 'more', checkId: null, text, link: '', firstSeenAt: now, lastSeenAt: now, overSince: null }
		];
		const own = demo.world.db.checks.find((c) => c.id === monitor('Mail sign-ins').checkId)!;
		demo.world.db.checks.push({
			...own,
			id: 'chk_more-mail',
			externalKey: 'mon_mail-sign-ins:problem:more',
			state: 'firing',
			summary: text
		});
		open('Mail sign-ins');
		await screen.findByText(/Last asked .*and it named none, but 1 entry wasn't looked at\./);
		cleanup();
		render(Monitors);
		const row = (await screen.findByRole('link', { name: 'Mail sign-ins' })).closest('tr')!;
		expect(within(row).getByText(text)).toBeTruthy();
		expect(said(row)).not.toContain('at least');
	});

	it("doesn't count another source's check with the same key as a problem", async () => {
		const own = demo.world.db.checks.find((c) => c.id === monitor('Mail sign-ins').checkId)!;
		demo.world.db.checks.push({
			...own,
			id: 'chk_stranger',
			sourceId: 'src_stranger',
			externalKey: 'mon_mail-sign-ins:problem:9f2c4a71e0b3d585',
			state: 'firing'
		});
		render(Monitors);
		const row = (await screen.findByRole('link', { name: 'Mail sign-ins' })).closest('tr')!;
		expect(said(row)).not.toContain('problem');
	});

	it('says why a problem that was seen more than once has no check', async () => {
		const row = demo.world.db.appProblems['mon_photos-library']!.find((p) => p.text === 'One import is waiting for a worker')!;
		row.firstSeenAt = new Date(Date.parse(row.lastSeenAt) - 600_000).toISOString();
		open('Photos library');
		const item = (await screen.findByText('One import is waiting for a worker')).closest('li')!;
		expect(said(item)).toContain('It has no check of its own, because this monitor has as many as it can.');
		expect(said(item)).not.toContain('Seen once');
	});

	it('shows what an app report named in the list, and files it under firing', async () => {
		render(Monitors);
		const row = (await screen.findByRole('link', { name: 'Photos library' })).closest('tr')!;
		expect(within(row).getByText('Answers')).toBeTruthy();
		// One problem counts and isn't muted; the muted one and the seen-once one don't.
		expect(within(row).getByText('1 problem').className).toContain('text-bad-text');
		cleanup();
		// Its own check is ok, but its problems file it under firing all the same.
		page.url = new URL('http://localhost/app/signals/monitors?state=firing');
		render(Monitors);
		await screen.findByRole('link', { name: 'Photos library' });
		expect(screen.queryByRole('link', { name: 'Mail sign-ins' })).toBeNull();
	});

	it('counts the left-out row as at least in the list, and still files under firing', async () => {
		// The check that says how much was left out, firing beside the one real problem.
		const storage = demo.world.db.checks.find((c) => c.externalKey === 'mon_photos-library:problem:9f2c4a71e0b3d585')!;
		demo.world.db.checks.push({
			...storage,
			id: 'chk_more-photos',
			externalKey: 'mon_photos-library:problem:more',
			name: 'Photos library – more problems'
		});
		render(Monitors);
		const row = (await screen.findByRole('link', { name: 'Photos library' })).closest('tr')!;
		expect(within(row).getByText('at least 1 problem')).toBeTruthy();
		cleanup();
		// With the real problem muted, only the left-out row fires: the report still files under firing.
		storage.muted = true;
		page.url = new URL('http://localhost/app/signals/monitors?state=firing');
		render(Monitors);
		await screen.findByRole('link', { name: 'Photos library' });
		expect(screen.queryByRole('link', { name: 'Mail sign-ins' })).toBeNull();
	});

	it('sorts the list by the state it shows, problems included', async () => {
		// Printer's own check fires; Photos library's own check is ok but its problems fire. Both rows show firing.
		const printer = demo.world.db.checks.find((c) => c.id === monitor('Printer').checkId)!;
		Object.assign(printer, { componentId: 'cmp_photos' });
		render(Monitors);
		// Wait for the component names to load, so the rows sit in their groups.
		await waitFor(() => expect(screen.getAllByRole('rowheader').map(said)).toContain('Backups 2'));
		const button = within(screen.getByRole('table', { name: 'Monitors' })).getByRole('button', { name: 'State' });
		const header = button.closest('th')!;
		button.click();
		await waitFor(() => expect(header.getAttribute('aria-sort')).toBe('ascending'));
		const rows = screen.getAllByRole('row').map(said);
		const photos = rows.findIndex((r) => r.includes('Photos library'));
		const printerRow = rows.findIndex((r) => r.includes('Printer'));
		expect(photos).toBeGreaterThanOrEqual(0);
		// Both show firing, so they keep their order; sorting by the own check would put Printer first.
		expect(photos).toBeLessThan(printerRow);
	});

	it('keeps the kind of a monitor on one line in the list', async () => {
		render(Monitors);
		const row = (await screen.findByRole('link', { name: 'Photos library' })).closest('tr')!;
		// "App report" is two words; the column gives them the room instead of breaking them over two lines.
		expect(within(row).getByText('App report').closest('td')!.className).toContain('whitespace-nowrap');
	});

	it('spaces the problems from the uptime below them like the other sections', async () => {
		open('Photos library');
		const problems = await screen.findByRole('region', { name: 'Problems' });
		const uptime = await screen.findByRole('region', { name: 'Uptime' });
		// One left column, spaced like the right-hand one: problems, then uptime, response time, incidents.
		const column = problems.parentElement!;
		expect(column.className).toContain('space-y-10');
		expect(uptime.parentElement!.parentElement).toBe(column);
	});

	it('shows the row that says how many more there are without a link or a button', async () => {
		const now = demo.world.now();
		demo.world.db.appProblems['mon_photos-library']!.push({
			key: 'more',
			checkId: null,
			text: '2 more problems than the 3 shown',
			link: '',
			firstSeenAt: now,
			lastSeenAt: now,
			overSince: null
		});
		open('Photos library');
		const row = (await screen.findByText('2 more problems than the 3 shown')).closest('li')!;
		expect(said(row)).toContain('First seen');
		expect(said(row)).not.toContain('Seen once');
		expect(within(row).queryByRole('link')).toBeNull();
		expect(within(row).queryByRole('button')).toBeNull();
	});

	it('shows a viewer the problems without the buttons that change them', async () => {
		demo.stop();
		demo = await signInToDemo('usr_mette');
		open('Photos library');
		const section = await screen.findByRole('region', { name: 'Problems' });
		await within(section).findByRole('link', { name: /^Its check Storage/ });
		expect(within(section).queryByRole('button', { name: /^Mute/ })).toBeNull();
		expect(within(section).getByRole('link', { name: /^Read more/ })).toBeTruthy();
	});

	it('says what an app report does: the request and how often, and no from', async () => {
		open('Photos library');
		const section = await screen.findByRole('region', { name: 'What it does' });
		const text = said(section);
		expect(text).toContain('App report');
		expect(text).toContain('Request');
		expect(text).toContain('photos-status');
		expect(text).toContain('Every 10 minutes');
		expect(text).not.toContain('From');
		expect(text).toContain('It asks every 10 minutes. A problem counts once two answers in a row have it.');
		// Response time and Check now stay.
		await screen.findByRole('region', { name: 'Response time' });
		expect(screen.getByRole('button', { name: 'Check now' })).toBeTruthy();
	});

	it('loads the problems again after Check now', async () => {
		open('Mail sign-ins');
		await screen.findByText('The app says nothing is wrong.');
		// The app names a problem meanwhile. Check now must show it at once, not at some later reload.
		const now = demo.world.now();
		(demo.world.db.appProblems['mon_mail-sign-ins'] ??= []).push({
			key: 'a1b2c3d4e5f60718',
			checkId: null,
			text: 'A sign-in expired',
			link: '',
			firstSeenAt: now,
			lastSeenAt: now,
			overSince: null
		});
		const check = screen.getByRole('button', { name: 'Check now' });
		check.click();
		await waitFor(() => expect(check.getAttribute('aria-busy')).toBe('true'));
		await waitFor(() => expect(check.getAttribute('aria-busy')).toBe('false'));
		// The reload Check now asks for includes the problems, so the new one is there already.
		expect(screen.queryByText('A sign-in expired')).not.toBeNull();
	});

	it("doesn't say an app report is fine after Check now", async () => {
		open('Photos library');
		await screen.findByRole('region', { name: 'Problems' });
		const check = screen.getByRole('button', { name: 'Check now' });
		check.click();
		await waitFor(() => expect(check.getAttribute('aria-busy')).toBe('true'));
		await waitFor(() => expect(check.getAttribute('aria-busy')).toBe('false'));
		// Its problems say what's wrong, so the answer says the app answered, not that all is fine.
		await waitFor(() => expect(toast.list.map((t) => t.text).join()).toMatch(/^Photos library answered in \d+ ms\.$/));
	});
});
