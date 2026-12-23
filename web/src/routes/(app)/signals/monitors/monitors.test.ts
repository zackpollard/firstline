import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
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
});
