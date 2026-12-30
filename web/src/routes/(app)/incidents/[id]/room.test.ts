import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeAll, describe, expect, it, onTestFinished, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { needs } from '#lib/needs/needs.svelte.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import RoomTest from './RoomTest.svelte';

// jsdom lays nothing out, so it has neither of these.
beforeAll(() => {
	const nothing = class {
		observe() {}
		unobserve() {}
		disconnect() {}
	};
	vi.stubGlobal('IntersectionObserver', nothing);
	vi.stubGlobal('ResizeObserver', nothing);
	Element.prototype.scrollTo ??= () => {};
});

type Demo = Awaited<ReturnType<typeof signInToDemo>>;

describe('the incident room', () => {
	let demo: Demo;
	const enter = async (user?: string, number = '142') => {
		demo = await signInToDemo(user);
		render(RoomTest, { number });
		await screen.findByRole('log');
	};
	afterEach(() => {
		cleanup();
		live.stop();
		clearShared();
		demo.stop();
		document.body.innerHTML = '';
	});
	const button = (name: string | RegExp) => screen.findByRole('button', { name });
	const type = (label: string | RegExp, value: string) => fireEvent.input(screen.getByLabelText(label), { target: { value } });

	const menu = async () => {
		const more = await button('More for #142');
		more.focus();
		await fireEvent.keyDown(more, { key: 'Enter' });
		return within(await screen.findByRole('menu'));
	};
	const startMerge = async () => {
		const items = await menu();
		await fireEvent.keyDown(await items.findByRole('menuitem', { name: 'Merge into…' }), { key: 'Enter' });
		return within(await screen.findByRole('dialog'));
	};

	it('offers the oldest incident first and lets a responder merge and separate again', async () => {
		demo = await signInToDemo('usr_tom');
		demo.world.openIncident(demo.world.system, { title: 'Uploads fail', parts: [], severity: 'minor' });
		render(RoomTest, { number: '142' });
		await screen.findByRole('log');
		expect(screen.getByRole('link', { name: '#144 Photos is slow' }).getAttribute('href')).toMatch(/incidents\/144$/);
		const dialog = await startMerge();
		const choices = dialog.getAllByRole<HTMLInputElement>('radio');
		expect(choices.map((c) => c.value)).toEqual(['143', '145']);
		expect(choices[0]?.checked).toBe(true);
		expect(dialog.getByText('Open for 5 h')).toBeTruthy();
		expect(dialog.getByText('#143 Backups is degraded')).toBeTruthy();
		choices[1]!.click();
		expect(
			await dialog.findByText('#142 closes and #145 goes on with its checks. Open questions and approvals of #142 are withdrawn.')
		).toBeTruthy();
		await type('Reason', 'Both use the same disk.');
		const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
		dialog.getByRole('button', { name: 'Merge into #145' }).click();
		const link = await screen.findByRole('link', { name: 'Merged into #145' });
		expect(link.getAttribute('href')).toMatch(/incidents\/145$/);
		const banner = within(link.closest<HTMLElement>('[role=alert]')!);
		expect(await banner.findByText('Tom Okafor')).toBeTruthy();
		expect(banner.getByText('Both use the same disk.')).toBeTruthy();
		expect(scroll.mock.contexts.some((element) => element instanceof Element && element.contains(link))).toBe(true);
		expect(screen.queryByRole('textbox')).toBeNull();
		expect(screen.queryByRole('button', { name: /More for|Reopen|postmortem|Correct it|Make it internal/ })).toBeNull();
		banner.getByRole('button', { name: 'Separate again' }).click();
		const undo = within(await screen.findByRole('dialog'));
		await type('Reason', 'Different disks.');
		undo.getByRole('button', { name: 'Separate again' }).click();
		expect(await button('More for #142')).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'Merged into #145' })).toBeNull();
		expect(demo.world.incident('145').mergedFrom).toEqual([]);
	});

	it('links to the incident that must be separated first after a second merge', async () => {
		demo = await signInToDemo();
		const world = demo.world;
		world.merge({ kind: 'user', id: 'usr_tom' }, world.incident('142'), world.incident('143'), 'Same disk.');
		render(RoomTest, { number: '144' });
		expect(await screen.findByRole('link', { name: 'Merged into #143' })).toBeTruthy();
		expect((await screen.findByRole('link', { name: '#142' })).getAttribute('href')).toBe('/app/incidents/142');
		expect(screen.queryByRole('button', { name: 'Separate again' })).toBeNull();
	});

	it('shows the refusal and keeps the reason', async () => {
		await enter();
		const dialog = await startMerge();
		demo.world.note('inc_143', 'note', demo.world.system, 'This was a practice run', '', { practice: true });
		await type('Reason', 'Same failure.');
		dialog.getByRole('button', { name: 'Merge into #143' }).click();
		expect(await dialog.findByText("A practice run can't be merged with a real incident.")).toBeTruthy();
		expect(dialog.getByDisplayValue('Same failure.')).toBeTruthy();
		expect(demo.world.incident('142').mergedInto).toBeNull();
	});

	it('leaves merge out when nothing else is open', async () => {
		demo = await signInToDemo();
		demo.world.setStatus(demo.world.system, demo.world.incident('143'), 'resolved');
		render(RoomTest, { number: '142' });
		await screen.findByRole('log');
		expect((await menu()).queryByRole('menuitem', { name: 'Merge into…' })).toBeNull();
	});

	it('keeps a viewer in the same room when the responder merges it', async () => {
		await enter('usr_mette');
		expect((await menu()).queryByRole('menuitem', { name: 'Merge into…' })).toBeNull();
		await fireEvent.keyDown(document.activeElement!, { key: 'Escape' });
		const story = await screen.findByRole('log');
		const world = demo.world;
		// Only the merge event reaches this browser.
		const publish = world.publish.bind(world);
		vi.spyOn(world, 'publish').mockImplementation((type, ...args) => {
			if (type === 'incident.merged') publish(type, ...args);
		});
		world.merge({ kind: 'agent' }, world.incident('142'), world.incident('143'), 'Both checks report a full disk.');
		const link = await screen.findByRole('link', { name: 'Merged into #143' });
		expect(screen.getByRole('log')).toBe(story);
		const banner = within(link.closest<HTMLElement>('[role=alert]')!);
		expect(await banner.findByText('the responder')).toBeTruthy();
		expect(banner.getByText('Both checks report a full disk.')).toBeTruthy();
		expect(
			screen.queryByRole('button', { name: /Separate again|More for|Reopen|postmortem|Correct it|Make it internal/ })
		).toBeNull();
		expect(screen.queryByRole('textbox')).toBeNull();
	});

	it('shows where the decision came from', async () => {
		await enter(undefined, '139');
		expect(await screen.findByText(/through Telegram/)).toBeTruthy();
	});
	it.each(['usr_tom', 'usr_mette'])('shows the proposal without a diff or controls to %s', async (user) => {
		await enter(user, '143');
		expect(await screen.findByText('An admin can review and approve this change.')).toBeTruthy();
		expect(screen.queryByText(/path: \/ready/)).toBeNull();
		expect(screen.queryByRole('button', { name: 'Approve and apply' })).toBeNull();
		expect(screen.queryByRole('button', { name: "Don't apply" })).toBeNull();
	});

	it('shows an admin the exact lines and takes a single decision', async () => {
		await enter(undefined, '143');
		expect(await screen.findByRole('heading', { name: 'backup/health.yaml' })).toBeTruthy();
		expect(screen.getByText(/path: \/ready/).textContent).toContain('Added');
		expect(screen.getByText(/path: \/health/).textContent).toContain('Removed');
		// The workflow decides, and what it does is the repository's own.
		expect(screen.getByText(/^Starts the repository’s workflow, which checks exactly this change/)).toBeTruthy();
		expect(screen.queryByText(/deploys|nothing is merged/)).toBeNull();
		expect(screen.queryByText('Approve similar')).toBeNull();
		const send = vi.spyOn(demo.world, 'setCall');
		const approve = await button('Approve and apply');
		approve.click();
		approve.click();
		expect(await screen.findByText(/Sending approval|Approved\. Waiting|Firstline will check/)).toBeTruthy();
		expect(await screen.findByText(/Approved by Priya Raman/)).toBeTruthy();
		expect(send.mock.calls.filter(([, data]) => data.status === 'approved')).toHaveLength(1);
		expect(screen.queryByRole('button', { name: 'Approve and apply' })).toBeNull();
	});

	it("shows the server's warning before the buttons, until someone decides", async () => {
		demo = await signInToDemo();
		const proposal = demo.world.db.proposals.find((p) => p.state === 'waiting')!;
		proposal.warning = 'This changes which version runs.';
		render(RoomTest, { number: '143' });
		const warning = await screen.findByText(proposal.warning);
		const approve = await button('Approve and apply');
		expect(warning.compareDocumentPosition(approve) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		(await button("Don't apply")).click();
		await waitFor(() => expect(screen.queryByText(proposal.warning!)).toBeNull());
	});

	it('declines without granting permission or starting the workflow', async () => {
		await enter(undefined, '143');
		(await button("Don't apply")).click();
		const card = within(screen.getByRole('article', { name: 'Fix the backup health check' }));
		expect(await card.findByText('Withdrawn')).toBeTruthy();
		expect(card.queryByRole('button')).toBeNull();
		expect(demo.world.db.grants).toHaveLength(0);
	});

	it('explains a stale decision and refreshes the proposal', async () => {
		await enter(undefined, '143');
		const approve = await button('Approve and apply');
		const { db } = demo.world;
		const call = db.toolCalls.find((c) => c.tool === 'propose_change' && c.status === 'pending_approval')!;
		call.status = 'expired';
		Object.assign(
			db.proposals.find((c) => c.id === call.id)!,
			{ state: 'withdrawn', sentence: 'This change expired.' }
		);
		approve.click();
		expect(await screen.findByText(/This approval request expired before anyone decided/)).toBeTruthy();
		expect(await screen.findByText('This change expired.')).toBeTruthy();
	});
	it.each([
		['142', '#needs', 'needs'],
		['143', '#change-', 'change-'],
		['142', '', undefined]
	])('goes to what a message about #%s asked for, if the address ends in %o', async (number, place, id) => {
		const gone = vi.spyOn(Element.prototype, 'scrollIntoView');
		onTestFinished(() => void (location.hash = ''));
		demo = await signInToDemo();
		const change = demo.world.db.proposals.find((p) => p.state === 'waiting')!.id;
		const full = (start: string) => (start.endsWith('change-') ? start + change : start);
		location.hash = full(place);
		render(RoomTest, { number });
		await screen.findByRole('log');
		const went = () => gone.mock.contexts.map((node) => (node as Element).id).filter(Boolean);
		if (id) await waitFor(() => expect(went()).toEqual([full(id)]));
		await button(number === '143' ? 'Approve and apply' : /^Approve$/);
		expect(went()).toEqual(id ? [full(id)] : []);
	});
	it('leaves people where they are when something comes in later', async () => {
		const gone = vi.spyOn(Element.prototype, 'scrollIntoView');
		location.hash = '#needs';
		onTestFinished(() => void (location.hash = ''));
		demo = await signInToDemo();
		const { db } = demo.world;
		const later = db.toolCalls.find((c) => c.incidentId === 'inc_142' && c.status === 'pending_approval')!;
		Object.assign(db, { pages: [], questions: [], toolCalls: db.toolCalls.filter((c) => c.status !== 'pending_approval') });
		render(RoomTest, { number: '142' });
		await screen.findByRole('log');
		await waitFor(() => expect(needs.sure).toBe(true));
		expect(document.getElementById('needs')).toBeNull();
		db.toolCalls.push(later);
		demo.world.publish('toolcall.changed', 'inc_142', later.id);
		await button('Approve');
		expect(gone.mock.contexts.some((node) => (node as Element).id === 'needs')).toBe(false);
	});
	it('links an undo to the original change', async () => {
		await enter(undefined, '140');
		const link = await screen.findByRole('link', { name: 'Use the new Music health check' });
		expect(document.querySelector(link.getAttribute('href')!)?.textContent).toContain('Music moved');
		expect(within(screen.getByRole('article', { name: 'Use the new Music health check' })).queryByRole('button')).toBeNull();
	});
	it.each([
		['waiting', 'Waiting'],
		['starting', 'Starting'],
		['running', 'Checks running'],
		['merged', 'Merged'],
		['failed', 'Failed'],
		['refused', 'Refused'],
		['unknown', 'Unknown'],
		['withdrawn', 'Withdrawn']
	] as const)('shows the %s outcome with its explanation and links', async (state, label) => {
		demo = await signInToDemo();
		const proposal = demo.world.db.proposals.find((p) => p.state === 'refused')!;
		proposal.state = state;
		render(RoomTest, { number: '138' });
		const card = within(await screen.findByRole('article', { name: proposal.title }));
		expect(card.getByText(label)).toBeTruthy();
		expect(card.getByText(proposal.sentence)).toBeTruthy();
		expect(card.getByRole('link', { name: 'Pull request' }).getAttribute('href')).toBe(proposal.pullUrl);
		expect(card.getByRole('link', { name: 'Workflow run' }).getAttribute('href')).toBe(proposal.runUrl);
		expect(card.queryByRole('button')).toBeNull();
	});
	it('shows what is wrong, who has it, and what it needs', async () => {
		await enter();
		expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Photos is down');
		expect(await screen.findByRole('heading', { name: '3 things need you' })).toBeTruthy();
		expect(screen.getByText('Working, and waiting for you')).toBeTruthy();
		expect(screen.getByRole('article', { name: 'Approve storage__set_quota' })).toBeTruthy();
	});

	it('shows why an unanswered request was withdrawn', async () => {
		demo = await signInToDemo();
		const call = demo.world.db.toolCalls.find((c) => c.tool === 'storage__set_quota' && c.status === 'pending_approval')!;
		call.status = 'cancelled';
		call.output = 'The incident ended before anybody answered.';
		render(RoomTest, { number: '142' });
		expect(await screen.findByText(call.output)).toBeTruthy();
		expect(screen.queryByRole('article', { name: 'Approve storage__set_quota' })).toBeNull();
	});

	it('approves similar calls with the patterns on screen', async () => {
		await enter('usr_tom');
		(await button('Approve similar')).click();
		const quota = await screen.findByLabelText('How far quota may vary');
		await fireEvent.change(quota, { target: { value: '[0-9]+G' } });
		(await button('Approve and allow similar')).click();
		await waitFor(() => expect(demo.world.db.grants).toHaveLength(1));
		expect(demo.world.db.grants[0]).toMatchObject({
			tool: 'storage__set_quota',
			createdBy: 'usr_tom',
			args: { dataset: 'tank/apps/photos-db', quota: '[0-9]+G' }
		});
	});

	it('goes on at the heading after similar calls were approved with the keyboard', async () => {
		await enter('usr_tom');
		const trigger = await button('Approve similar');
		trigger.focus();
		trigger.click();
		const submit = await button('Approve and allow similar');
		submit.focus();
		submit.click();
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		await waitFor(() => expect(document.activeElement).toBe(document.getElementById('needs-title')));
		expect(await screen.findByRole('heading', { name: '2 things need you' })).toBe(document.activeElement);
	});

	it('goes on at the heading after someone else decided about similar calls first', async () => {
		await enter('usr_tom');
		const trigger = await button('Approve similar');
		trigger.focus();
		trigger.click();
		const submit = await button('Approve and allow similar');
		const { db } = demo.world;
		db.toolCalls = db.toolCalls.map((c) =>
			c.status === 'pending_approval' ? { ...c, status: 'approved' as const, decidedBy: 'usr_priya' } : c
		);
		submit.focus();
		submit.click();
		const dialog = screen.getByRole('dialog');
		await waitFor(() => expect(dialog.textContent).toContain('Priya Raman already approved this call.'));
		await waitFor(() => expect(screen.queryByRole('article', { name: 'Approve storage__set_quota', hidden: true })).toBeNull());
		expect(dialog.contains(document.activeElement)).toBe(true);
		within(dialog).getByRole('button', { name: 'Cancel' }).click();
		await waitFor(() => expect(document.activeElement).toBe(document.getElementById('needs-title')));
	});

	it('shows the script fields and keeps a deployment override specific to one choice', async () => {
		await enter();
		(await button('Run a tool')).click();
		const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
		const choose = async (name: RegExp) => {
			(await dialog.findByLabelText('Tool')).click();
			await fireEvent.pointerUp(await screen.findByRole('option', { name }));
		};
		await choose(/^docker_restart/);
		const warning = /Proceed even if health is starting/;
		(await dialog.findByRole('checkbox', { name: warning })).click();
		await choose(/^script_rerun-backup/);
		expect(await dialog.findByText(/Host owner's description/)).toBeTruthy();
		expect(await dialog.findByRole('option', { name: 'photos' })).toBeTruthy();
		expect(await dialog.findByLabelText(/^label/)).toBeTruthy();
		expect(dialog.queryByRole('checkbox', { name: warning })).toBeNull();
		await choose(/^docker_restart/);
		expect((await dialog.findByRole<HTMLInputElement>('checkbox', { name: warning })).checked).toBe(false);
	});

	it('asks for what a script needs on the chosen host', async () => {
		demo = await signInToDemo();
		const { runners } = demo.world.db;
		const script = runners.find((r) => r.name === 'atlas')!.tools.find((t) => t.name === 'script_rerun-backup')!;
		runners
			.find((r) => r.name === 'juno')!
			.tools.push({
				...script,
				description: "Host owner's description: Send an archive to the garage.",
				schema: {
					type: 'object',
					properties: {
						archive: { type: 'string', description: 'Archive name' },
						scope: { type: 'string', enum: ['', 'old'], description: 'Which half' }
					},
					required: ['archive', 'scope']
				}
			});
		render(RoomTest, { number: '142' });
		await screen.findByRole('log');
		(await button('Run a tool')).click();
		const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
		(await dialog.findByLabelText('Tool')).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^script_rerun-backup/ }));
		const pick = async (label: RegExp, option: string) => {
			const select = await dialog.findByLabelText<HTMLSelectElement>(label);
			const options = [...select.options];
			select.selectedIndex = options.findIndex((o) => o.textContent === option);
			await fireEvent.change(select);
		};
		await pick(/^On which host/, 'atlas');
		expect(await dialog.findByText(/verify the archive/)).toBeTruthy();
		await pick(/^scope/, 'photos');
		await pick(/^On which host/, 'juno');
		expect(await dialog.findByText(/Send an archive to the garage/)).toBeTruthy();
		expect(dialog.queryByText(/verify the archive/)).toBeNull();
		expect(dialog.queryByLabelText(/^label/)).toBeNull();
		await fireEvent.input(await dialog.findByLabelText(/^archive/), { target: { value: 'nightly' } });
		await fireEvent.input(dialog.getByLabelText(/^Why/), { target: { value: 'It failed.' } });
		const add = vi.spyOn(demo.world, 'addCall');
		(await dialog.findByRole('button', { name: 'Run script_rerun-backup' })).click();
		expect(await dialog.findByText('Fill this in.')).toBeTruthy(); // photos meant nothing here
		await pick(/^scope/, '“”');
		(await dialog.findByRole('button', { name: 'Run script_rerun-backup' })).click();
		await waitFor(() => expect(add).toHaveBeenCalled());
		expect(add.mock.calls[0]!.slice(2, 5)).toEqual([
			script.name,
			runners.find((r) => r.name === 'juno')!.id,
			{ archive: 'nightly', scope: '' }
		]);
		expect(await dialog.findByRole('button', { name: 'Done' }, { timeout: 3_000 })).toBeTruthy();
	});

	it("starts with the chosen host's defaults when its script arrives after the choice", async () => {
		demo = await signInToDemo();
		const { runners } = demo.world.db;
		const script = runners.find((r) => r.name === 'atlas')!.tools.find((t) => t.name === 'script_rerun-backup')!;
		const juno = runners.find((r) => r.name === 'juno')!;
		const label = { type: 'string', enum: ['', 'nightly'], default: 'nightly' };
		const scope = { type: 'string', enum: ['photos', 'old'] };
		juno.tools.push({ ...script, schema: { type: 'object', properties: { scope, label }, required: ['scope'] } });
		const answer = globalThis.fetch;
		const loaded = Promise.withResolvers<void>();
		vi.stubGlobal('fetch', async (request: Request) => {
			if (request.url.endsWith('/api/v1/runners')) await loaded.promise;
			return answer(request);
		});
		render(RoomTest, { number: '142' });
		await screen.findByRole('log');
		(await button('Run a tool')).click();
		const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
		(await dialog.findByLabelText('Tool')).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^script_rerun-backup/ }));
		const host = await dialog.findByLabelText<HTMLSelectElement>(/^On which host/);
		host.selectedIndex = [...host.options].findIndex((o) => o.textContent === 'juno');
		await fireEvent.change(host);
		const chosen = await dialog.findByLabelText<HTMLSelectElement>(/^scope/);
		chosen.selectedIndex = [...chosen.options].findIndex((o) => o.textContent === 'photos');
		await fireEvent.change(chosen);
		await fireEvent.input(dialog.getByLabelText(/^Why/), { target: { value: 'It failed.' } });
		loaded.resolve();
		await waitFor(() => expect(dialog.getByLabelText(/^label/).tagName).toBe('SELECT'));
		expect(dialog.getByLabelText<HTMLSelectElement>(/^label/).selectedOptions[0]!.textContent).toBe('nightly');
		const add = vi.spyOn(demo.world, 'addCall');
		(await dialog.findByRole('button', { name: 'Run script_rerun-backup' })).click();
		await waitFor(() => expect(add).toHaveBeenCalled());
		expect(add.mock.calls[0]!.slice(2, 5)).toEqual([script.name, juno.id, { scope: 'photos', label: 'nightly' }]);
		expect(await dialog.findByRole('button', { name: 'Done' }, { timeout: 3_000 })).toBeTruthy();
	});

	it('takes a script of several lines as it is typed', async () => {
		await enter();
		(await button('Run a tool')).click();
		const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
		(await dialog.findByLabelText('Tool')).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^run_command/ }));
		await fireEvent.change(await dialog.findByLabelText('On which host'), { target: { value: 'atlas' } });
		const script = 'cd /srv/photos\n\n  rm -f "app lock"\n';
		const field = await dialog.findByLabelText<HTMLTextAreaElement>(/^command/);
		expect(field.tagName).toBe('TEXTAREA'); // a single line drops the breaks and joins two commands into one
		await fireEvent.input(field, { target: { value: script } });
		for (const [label, value] of [
			[/^expected/, 'It starts.'],
			[/^seconds/, '5'],
			[/^Why/, 'It hangs.']
		] as const) {
			const other = dialog.getByLabelText(label);
			expect(other.tagName).toBe('INPUT');
			await fireEvent.input(other, { target: { value } });
		}
		const add = vi.spyOn(demo.world, 'addCall');
		(await dialog.findByRole('button', { name: 'Run run_command' })).click();
		await waitFor(() => expect(add).toHaveBeenCalled());
		expect(add.mock.calls[0]![4]).toMatchObject({ command: script, expected: 'It starts.', seconds: 5 });
	});

	it('keeps what was typed when the host is chosen after it', async () => {
		await enter();
		(await button('Run a tool')).click();
		const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
		(await dialog.findByLabelText('Tool')).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^docker_logs/ }));
		const container = await dialog.findByLabelText<HTMLInputElement>(/^container/);
		await fireEvent.input(container, { target: { value: 'photos' } });
		await fireEvent.change(dialog.getByLabelText('On which host'), { target: { value: 'atlas' } });
		expect(dialog.getByLabelText<HTMLInputElement>(/^container/).value).toBe('photos');
	});

	it('takes a reason for reading what a host doesn’t list', async () => {
		await enter();
		(await button('Run a tool')).click();
		const dialog = within(await screen.findByRole('dialog', { name: 'Run a tool' }));
		(await dialog.findByLabelText('Tool')).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^read_file/ }));
		await fireEvent.change(await dialog.findByLabelText('On which host'), { target: { value: 'atlas' } });
		const add = vi.spyOn(demo.world, 'addCall');
		const read = async (path: string) => {
			await fireEvent.input(dialog.getByLabelText(/^path/), { target: { value: path } });
			const run = await dialog.findByRole('button', { name: 'Run read_file' });
			run.click();
			await waitFor(() => expect(run.getAttribute('aria-busy')).toBe('true'));
			await waitFor(() => expect(run.getAttribute('aria-busy')).toBe('false'), { timeout: 3_000 });
		};
		await read('/srv/photos/compose.yaml');
		expect(add).toHaveBeenCalledOnce();
		await read('/etc/exports');
		await dialog.findByText(/^This is required, because \/etc\/exports isn't on this host's list\./);
		const why = dialog.getByLabelText<HTMLInputElement>('Why (optional)');
		expect(why.getAttribute('aria-invalid')).toBe('true');
		await fireEvent.input(why, { target: { value: 'To see what it shares.' } });
		await read('/etc/exports');
		expect(add).toHaveBeenCalledTimes(2);
		expect(add.mock.calls[1]!.slice(4)).toEqual([
			{ path: '/etc/exports' },
			expect.objectContaining({ reason: 'To see what it shares.' })
		]);
	});

	it('warns that a tool may have run when the server fails after it was asked to', async () => {
		await enter();
		const answer = globalThis.fetch;
		let status = 0;
		let asked = 0;
		vi.stubGlobal('fetch', (request: Request) => {
			if (!request.url.includes('/tools/')) return answer(request);
			asked += 1;
			return Promise.resolve(Response.json({ status, detail: 'no' }, { status }));
		});
		(await button('Run a tool')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Run a tool' });
		(await within(dialog).findByLabelText('Tool')).click();
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /^docker_ps/ }));
		await fireEvent.change(await within(dialog).findByLabelText('On which host'), { target: { value: 'atlas' } });
		const answered = async (code: number) => {
			status = code;
			const before = asked;
			const run = await button('Run docker_ps');
			run.click();
			await waitFor(() => expect(asked).toBe(before + 1));
			await waitFor(() => expect(run.getAttribute('aria-busy')).toBe('false'));
			return dialog.textContent;
		};
		expect(await answered(500)).toContain('No result came back, so docker_ps may have run.');
		expect(await answered(503)).toContain('No result came back, so docker_ps may have run.');
		expect(await answered(403)).not.toContain('may have run');
	});

	it.each(['142', '139'])('records that #%s was a practice run, and takes it back', async (number) => {
		await enter(undefined, number);
		const choose = async (name: string) => {
			(await button(`More for #${number}`)).focus();
			await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
			await fireEvent.keyDown(await screen.findByRole('menuitem', { name }), { key: 'Enter' });
		};
		await choose('It was a practice run');
		expect(await screen.findByText("It's remembered as a practice run.")).toBeTruthy();
		await choose("It wasn't a practice run");
		expect(await screen.findByText('It counts as a real incident.')).toBeTruthy();
		const said = demo.world.db.timeline.slice(-2).map((e) => e.title);
		expect(said).toEqual(['This was a practice run', "This wasn't a practice run"]);
	});

	it('says why a rule kept it from being recorded as a practice run', async () => {
		await enter();
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', (request: Request) =>
			request.url.includes('/tools/mark_practice')
				? Promise.resolve(Response.json({ status: 'denied', output: 'A rule denies this.' }))
				: answer(request)
		);
		(await button('More for #142')).focus();
		await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
		await fireEvent.keyDown(await screen.findByRole('menuitem', { name: 'It was a practice run' }), { key: 'Enter' });
		expect(await screen.findByText('A rule denies this.')).toBeTruthy();
	});

	it('previews the title as it is once the incident is resolved', async () => {
		demo = await signInToDemo();
		const incident = demo.world.incident('142');
		const degraded = {
			impact: 'degraded' as const,
			checkImpact: 'degraded' as const,
			manualImpact: null,
			worstImpact: 'outage' as const
		};
		await demo.world.touch(incident, { publicTitle: '', components: incident.components.map((c) => ({ ...c, ...degraded })) });
		render(RoomTest, { number: '142' });
		(await button('Resolve')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Resolve #142?' });
		await type(/^Tell outsiders/, 'It works again.');
		await waitFor(() => expect(within(dialog).getByRole('figure').textContent).toMatch(/(was|were) unavailable/));
	});

	it('says when a higher severity pages nobody again', async () => {
		demo = await signInToDemo();
		const { db } = demo.world;
		await demo.world.touch(demo.world.incident('142'), { severity: 'major' });
		render(RoomTest, { number: '142' });
		(await button(/Change the severity/)).click();
		const dialog = await screen.findByRole('dialog', { name: 'How bad is it?' });
		within(dialog)
			.getByRole('radio', { name: /^Critical/ })
			.click();
		await waitFor(() => expect(dialog.textContent).toContain('There was a page for this severity already'));
		db.pages = db.pages.map((p) => ({ ...p, reasons: p.reasons.filter((r) => r.kind !== 'severity') }));
		demo.world.publish('page.changed', 'inc_142', 'pag_142');
		await waitFor(() => expect(dialog.textContent).toContain('sends no new message for it'));
		demo.world.patch(db.pages, 'pag_142', { status: 'acked' });
		demo.world.publish('page.changed', 'inc_142', 'pag_142');
		await waitFor(() => expect(dialog.textContent).toContain('Whoever is on call is paged, whatever the hour.'));
	});

	it('offers similar calls with the number that was sent, also inside a list', async () => {
		demo = await signInToDemo('usr_tom');
		const answer = globalThis.fetch;
		// The server writes the action from the stored call. By now JavaScript has rounded the argument beside it.
		vi.stubGlobal('fetch', async (request: Request) => {
			const response = await answer(request);
			if (!/\/(room|waiting)$/.test(request.url)) return response;
			const text = await response.text();
			return new Response(
				text.replaceAll('"60G"', '{"ids":[9007199254740993]}').replaceAll('\\"60G\\"', '{\\"ids\\":[9007199254740993]}'),
				{
					headers: response.headers
				}
			);
		});
		render(RoomTest, { number: '142' });
		(await button('Approve similar')).click();
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Exactly {"ids":[9007199254740993]}');
		expect(dialog.textContent).not.toContain('9007199254740992');
	});

	it('keeps what is written to the responder, to people and to the public apart', async () => {
		await enter();
		await type('Message to the responder', 'the password is on the fridge');
		(await button('Note')).click();
		const note = (await screen.findByLabelText('Note for people signed in here')) as HTMLTextAreaElement;
		expect(note.value).toBe('');

		(await button('Public update')).click();
		const outside = (await screen.findByLabelText('What people should know')) as HTMLTextAreaElement;
		expect(outside.value).toBe('');
		const before = demo.world.db.updates.length;
		const said = demo.world.db.messages.length;
		await type('What people should know', 'We are restarting atlas.');
		const dialog = screen.getByRole('dialog', { name: 'Post a public update' });
		expect(within(dialog).getByRole('figure').textContent).toContain('We are restarting atlas.');
		expect(dialog.textContent).toContain('the internal name atlas');
		expect(demo.world.db.updates).toHaveLength(before);
		(await button('Publish it anyway')).click();
		await waitFor(() => expect(demo.world.db.updates).toHaveLength(before + 1));
		expect(demo.world.db.messages).toHaveLength(said);
	});

	it('takes the refusal to resolve, and then that the checks are wrong', async () => {
		await enter();
		(await button('Resolve')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Resolve #142?' });
		expect(dialog.textContent).toContain('photos-db port');
		(await button('Resolve incident')).click();
		await waitFor(() =>
			expect(dialog.textContent).toMatch(/can't be resolved while checks are firing: Photos website, photos-db port/)
		);
		expect(demo.world.incident('142').status).toBe('identified');

		within(dialog).getByRole('checkbox', { name: 'These checks are wrong. Resolve it anyway' }).click();
		(await button('Resolve incident')).click();
		await waitFor(() => expect(demo.world.incident('142').status).toBe('resolved'));
		expect(demo.world.find(demo.world.db.checks, 'chk_photos-website').state).toBe('unknown');
		expect(await button('Reopen')).toBeTruthy();
		expect(screen.queryByRole('heading', { name: /need/ })).toBeNull();
	});

	it('says that the responder cleared a check, and what it saw', async () => {
		demo = await signInToDemo();
		const incident = demo.world.incident('142');
		const data = { checkId: 'chk_gone', from: 'firing', to: 'unknown' };
		const title = 'The responder cleared the check “photos-web”';
		demo.world.note(
			incident.id,
			'recovery',
			{ kind: 'agent', id: 'run' },
			title,
			'Its container is gone, and no alarm is left.',
			data
		);
		render(RoomTest, { number: '142' });
		const line = (await within(await screen.findByRole('log')).findByText(title, { exact: false })).closest('li')!;
		expect(line.textContent).toContain('Its container is gone, and no alarm is left.');
		expect(line.textContent).not.toMatch(/by the responder|recovered/i);
	});

	it.each(['monitoring', 'resolved'] as const)(
		"doesn't say that a component recovered when its check was cleared, %s",
		async (status) => {
			demo = await signInToDemo();
			const incident = demo.world.incident('142');
			const at = demo.world.now();
			demo.world.patch(demo.world.db.incidents, incident.id, {
				status,
				resolvedAt: status === 'resolved' ? at : null,
				components: incident.components.map((c) => ({
					...c,
					...{ impact: 'none' as const, checkImpact: 'none' as const, manualImpact: null, recoveredAt: at, unproven: true }
				}))
			});
			render(RoomTest, { number: '142' });
			const heading = await screen.findByRole('heading', {
				name: status === 'resolved' ? 'What was affected' : "What's affected"
			});
			const section = heading.closest('section')!;
			expect(section.textContent).toMatch(/, cleared\s+just now/);
			expect(section.textContent).not.toMatch(/recovered/i);
			if (status === 'monitoring') expect(section.textContent).toContain('No longer affected');
		}
	);

	it('still asks for someone when everybody was paged and nobody answered', async () => {
		demo = await signInToDemo();
		const { db } = demo.world;
		db.questions = [];
		db.toolCalls = db.toolCalls.filter((c) => c.status !== 'pending_approval');
		demo.world.patch(db.pages, 'pag_142', { status: 'exhausted', reasons: db.pages[0]!.reasons.slice(0, 1) });
		render(RoomTest, { number: '142' });
		expect(await screen.findByRole('heading', { name: '1 thing needs you' })).toBeTruthy();
		(await button("I've got it")).click();
		await waitFor(() => expect(demo.world.find(db.pages, 'pag_142').status).toBe('acked'));
		await waitFor(() => expect(screen.queryByRole('heading', { name: '1 thing needs you' })).toBeNull());
	});

	it('asks again when other checks fail than the ones someone called wrong', async () => {
		await enter();
		demo.world.setCheck('chk_photos-website', 'ok', '200 OK');
		(await button('Resolve')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Resolve #142?' });
		const wrong = () => within(dialog).getByRole('checkbox', { name: /wrong. Resolve it anyway/ }) as HTMLInputElement;
		await waitFor(() => expect(dialog.textContent).not.toContain('Photos website'));
		wrong().click();
		await waitFor(() => expect(wrong().checked).toBe(true));
		const { incidentId } = demo.world.find(demo.world.db.checks, 'chk_photos-db-port');
		demo.world.patch(demo.world.db.checks, 'chk_photos-website', { incidentId });
		for (const link of demo.world.db.checkLinks) if (link.checkId === 'chk_photos-website') link.clearedAt = null;
		demo.world.setCheck('chk_photos-website', 'firing', 'Down again');
		await waitFor(() => expect(dialog.textContent).toContain('Photos website'));
		await waitFor(() => expect(wrong().checked).toBe(false));
	});

	it("only saves what was changed, so the responder's newer summary stays", async () => {
		await enter();
		(await button('More for #142')).click();
		await fireEvent.keyDown(await button('More for #142'), { key: 'Enter' });
		(await screen.findByRole('menuitem', { name: 'Change the title or summary' })).click();
		const title = await screen.findByLabelText('Title');
		demo.world.touch(demo.world.incident('142'), { summary: 'The quota is raised.' });
		await fireEvent.input(title, { target: { value: 'Photos is out of space' } });
		(await button('Save')).click();
		await waitFor(() => expect(demo.world.incident('142').title).toBe('Photos is out of space'));
		expect(demo.world.incident('142').summary).toBe('The quota is raised.');
	});

	it('says so when the story cannot be loaded, and offers to try again', async () => {
		demo = await signInToDemo();
		const answer = globalThis.fetch;
		let broken = true;
		vi.stubGlobal('fetch', (request: Request) =>
			broken && request.url.endsWith('/room') ? Promise.resolve(new Response('', { status: 500 })) : answer(request)
		);
		render(RoomTest, { number: '142' });
		expect(await screen.findByText("This didn't load")).toBeTruthy();
		expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Photos is down');
		broken = false;
		(await button('Try again')).click();
		expect(await screen.findByRole('log')).toBeTruthy();
	});

	it('sets a floor under what the checks say, and says that it keeps the incident open', async () => {
		await enter();
		(await button(/^Change\s*Photos$/)).click();
		const dialog = await screen.findByRole('dialog', { name: 'How is Photos?' });
		expect(within(dialog).getByRole('radio', { name: /^Its checks/ })).toHaveProperty('checked', true);
		expect(dialog.textContent).toContain("Right now they say that it's down.");
		within(dialog)
			.getByRole('radio', { name: /^You: it's degraded/ })
			.click();
		await waitFor(() => expect(dialog.textContent).toContain('the worse of the two counts'));
		expect(dialog.textContent).toContain('The incident stays open until you set it back');
		within(dialog).getByRole('button', { name: 'Save' }).click();
		const part = () => demo.world.incident('142').components[0]!;
		await waitFor(() => expect(part().manualImpact).toBe('degraded'));
		expect(part().impact).toBe('outage');
		expect(await screen.findByText("Set to degraded by hand, but its checks say it's worse: outage.")).toBeTruthy();

		for (const check of demo.world.db.checks.filter((c) => c.incidentId === 'inc_142')) demo.world.setCheck(check.id, 'ok', 'OK');
		expect((await screen.findAllByText(/stays open because someone set the impact on Photos by hand/)).length).toBe(2);
	});

	it('says what a resolved incident hit, not that nothing is affected', async () => {
		await enter('usr_priya', '139');
		const heading = screen.getByRole('heading', { name: 'What was affected' });
		const section = heading.closest('section')!;
		expect(within(section).getAllByText('Was down')).toHaveLength(7);
		expect(section.textContent).not.toContain('No impact');
	});

	it('publishes a postmortem only with a public incident', async () => {
		await enter('usr_priya', '139');
		await demo.world.touch(demo.world.incident('139'), { public: false, postmortemPublic: false });
		(await button('Edit the postmortem')).click();
		const box = await screen.findByRole('checkbox', { name: 'Show it on the status page' });
		await waitFor(() => expect(box).toHaveProperty('disabled', true));
		expect(box).toHaveProperty('checked', false);
		(await button('Save')).click();
		await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'Show it on the status page' })).toBeNull());
		expect(demo.world.incident('139').postmortemPublic).toBe(false);
	});

	it("doesn't name people to page before it knows whose policy counts", async () => {
		demo = await signInToDemo();
		const answer = globalThis.fetch;
		vi.stubGlobal('fetch', (request: Request) =>
			request.url.endsWith('/api/v1/components') ? Promise.resolve(new Response('', { status: 500 })) : answer(request)
		);
		demo.world.patch(demo.world.db.pages, 'pag_142', { status: 'acked' });
		render(RoomTest, { number: '142' });
		(await button('Page someone')).click();
		const dialog = await screen.findByRole('dialog', { name: 'Page someone' });
		await waitFor(() => expect(dialog.textContent).toContain("Who this goes to couldn't be loaded."));
		expect(dialog.textContent).not.toMatch(/straight away|waits until/);
	});

	it('shows a word that must never go public on the field that has it, in every form', async () => {
		const refusal = 'It contains "Project Osprey", which must never go public.';
		const text = 'This is part of project-osprey.';
		const shown = async (label: string | RegExp) => {
			const dialog = screen.getByRole('dialog');
			expect(within(dialog).getByText("This can't be published")).toBeTruthy();
			expect(within(dialog).queryByRole('button', { name: 'Publish it anyway' })).toBeNull();
			within(dialog)
				.getByRole('button', { name: /^(Publish|Save and publish|Move to)/ })
				.click();
			await within(dialog).findByText(refusal);
			const field = within(dialog).getByLabelText(label);
			expect(field.getAttribute('aria-invalid')).toBe('true');
			expect(document.getElementById(field.getAttribute('aria-describedby')!.split(' ').at(-1)!)!.textContent).toContain(refusal);
			within(dialog).getByRole('button', { name: 'Close' }).click();
			await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		};
		await enter('usr_priya');
		const { updates } = demo.world.db;
		const before = updates.length;

		(await button('Public update')).click();
		await screen.findByRole('dialog');
		await type('What people should know', text);
		await shown('What people should know');

		(await button(/Change the status/)).click();
		await screen.findByRole('dialog');
		await type(/^Tell outsiders/, text);
		await shown(/^Tell outsiders/);

		expect(demo.world.db.updates).toHaveLength(before);
		expect(demo.world.incident('142').status).not.toBe('monitoring');
	});

	it('links to the page the responder read', async () => {
		demo = await signInToDemo();
		const url = 'https://docs.example.com/photos';
		const call = demo.world.db.toolCalls.find((c) => c.incidentId === demo.world.incident('142').id && c.tool === 'docker_logs')!;
		demo.world.setCall(call.id, { tool: 'read_web_page', runnerId: null, args: { url } });
		render(RoomTest, { number: '142' });
		(await button(/read_web_page/)).click();
		const link = await screen.findByRole('link', { name: url });
		expect(link.getAttribute('href')).toBe(url);
		expect(link.getAttribute('rel')).toBe('noreferrer');
	});

	it('loads the rest of a long output when someone opens it', async () => {
		await enter();
		const story = screen.getByRole('log');
		within(story)
			.getByRole('button', { name: /docker_logs/ })
			.click();
		await waitFor(() => expect(story.textContent).toContain('aborting startup due to startup process failure'));
		expect(story.textContent).not.toContain('This is only the beginning');
	});

	it('tells a call that never ran from one that may have', async () => {
		await enter('usr_priya', '139');
		const story = screen.getByRole('log');
		expect(within(story).getByText('May have run')).toBeTruthy();
		expect(within(story).getByText("Didn't run")).toBeTruthy();
		expect(story.textContent).toContain('The call never reached the runner. Check that the runner is online.');
		expect(story.textContent).toContain('Check what it did before anyone runs it again');
	});

	it('asks before it takes the incident from a script that runs', async () => {
		demo = await signInToDemo();
		const call = demo.world.db.toolCalls.find((c) => c.incidentId === demo.world.incident('142').id)!;
		demo.world.setCall(call.id, { tool: 'run_command', status: 'running', finishedAt: null });
		render(RoomTest, { number: '142' });
		await screen.findByRole('log');
		(await button(/Change who has it/)).click();
		const owner = within(await screen.findByRole('dialog', { name: 'Who has it?' }));
		expect(owner.getByText(/An approved command hasn't ended yet/)).toBeTruthy();
		owner.getByRole('button', { name: 'Cancel' }).click();
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		(await button(/^Take it/)).click();
		const dialog = within(await screen.findByRole('alertdialog', { name: 'Take #142?' }));
		expect(dialog.getByText(/^An approved command hasn't ended yet/)).toBeTruthy();
		expect(demo.world.incident('142').ownerKind).not.toBe('user');
		dialog.getByRole('button', { name: 'Take it' }).click();
		await waitFor(() => expect(demo.world.incident('142').ownerKind).toBe('user'));
	});

	it('lets viewers read everything and change nothing', async () => {
		await enter('usr_mette');
		expect(await screen.findByRole('heading', { name: 'Waiting for a responder' })).toBeTruthy();
		expect(screen.getByText('Working, and waiting for a person')).toBeTruthy();
		expect(screen.queryByLabelText('Message to the responder')).toBeNull();
		expect(screen.queryByRole('button', { name: /Change the severity/ })).toBeNull();
		for (const name of [/^Take it/, /^Resolve/, /^Approve \(/, /^I've got it/])
			expect((await button(name)).getAttribute('aria-disabled'), String(name)).toBe('true');
	});

	it('tells a long incident once, with the output of a tool on demand', async () => {
		await enter('usr_priya', '139');
		const story = screen.getByRole('log');
		expect(within(story).getAllByText(/Last night’s copy is too old/)).toHaveLength(1);
		expect(story.textContent).not.toContain('on line power');
		within(story)
			.getByRole('button', { name: /journal/ })
			.click();
		await waitFor(() => expect(story.textContent).toContain('on line power'));
		(await button('Public')).click();
		await waitFor(() => expect(within(story).queryByText('journal')).toBeNull());
		expect(within(story).getAllByRole('article')).toHaveLength(3);
	});

	it("links an app report's problem check to the app report, and never to the app itself", async () => {
		demo = await signInToDemo();
		const check = demo.world.db.checks.find((c) => c.externalKey === 'mon_photos-library:problem:9f2c4a71e0b3d585')!;
		demo.world.db.checkLinks.push({ incidentId: 'inc_142', checkId: check.id, joinedAt: demo.world.now(), clearedAt: null });
		demo.world.patch(demo.world.db.checks, check.id, { incidentId: 'inc_142' });
		render(RoomTest, { number: '142' });
		const heading = await screen.findByRole('heading', { name: "What's affected" });
		const section = heading.closest('section')!;
		// Worked out from the check's key: the monitor's page in the console.
		const link = await within(section).findByRole('link', { name: 'Photos library – Storage for originals is almost full' });
		expect(link.getAttribute('href')).toBe('/app/signals/monitors/mon_photos-library');
		// Nothing of the app's own is stored in the check's url, so no outside link appears on its row.
		const row = link.closest('li')!;
		expect(within(row).queryByRole('link', { name: /where it comes from/ })).toBeNull();
		// Other checks keep their plain name.
		expect(within(section).queryByRole('link', { name: 'Photos website' })).toBeNull();
	});
});
