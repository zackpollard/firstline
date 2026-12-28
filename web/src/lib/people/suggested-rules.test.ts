import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SuggestedRule } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import PolicyPage from '../../routes/(app)/responder/policy/+page.svelte';
import { signInToDemo } from '../../test-helpers.ts';

type Demo = Awaited<ReturnType<typeof signInToDemo>>;
let demo: Demo;
const said = () => toast.list.map((t) => t.text);

beforeEach(() => {
	toast.list = [];
});
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
});

async function enter(user?: string, before?: (world: Demo['world']) => void) {
	demo = await signInToDemo(user);
	before?.(demo.world);
	render(PolicyPage);
	await screen.findByRole('heading', { name: 'Rules' });
}
/** Changes what the server says about suggestions, for states that the demo hasn't got. */
function answersWith(change: (it: SuggestedRule) => object) {
	const answer = globalThis.fetch;
	vi.stubGlobal('fetch', async (request: Request) => {
		const response = await answer(request);
		if (!request.url.endsWith('/suggested-rules')) return response;
		return Response.json(((await response.json()) as SuggestedRule[]).map((it) => ({ ...it, ...change(it) })));
	});
}
const card = (words = /^Run “zpool status …” on atlas/) => screen.findByRole('article', { name: words });
const press = (within_: HTMLElement, name: string | RegExp) => within(within_).getByRole('button', { name }).click();
const names = () => demo.world.db.policyRules.map((rule) => rule.name);

describe('a suggested rule', () => {
	it('shows what the rule means, what the server knows and what the responder says, apart from each other', async () => {
		await enter();
		const it = await card();
		// The words alone leave out which script it was.
		await waitFor(() => expect(within(it).getAllByText('zpool status tank')).toHaveLength(2));
		await within(it).findAllByText(/Priya Raman approved it\./);
		const text = it.textContent.replace(/\s+/g, ' ');
		expect(within(it).getByText('{name}', { selector: 'code' }).closest('li')!.textContent).toMatch(/is one name: letters/);
		expect(text).toContain('container none, so not inside one');
		expect(text).toMatch(/Needed this time Run a script on atlas, .+ Priya Raman approved it\./);
		expect(text).toMatch(/The responder says: “To see whether the disks/);
		expect(text).toContain('It had to ask for this twice, and both were approved.');
		expect(text).toContain('It becomes rule 8, directly above “Scripts on atlas need a person”.');
		expect(text).toContain('“Hands off mail” stays above it and still decides first.');
		expect(text).toMatch(/Nothing changes until an admin approves it\. That’s possible until \d+ \w+\./);
		expect(within(await card(/^Change “…\/health.yaml”/)).getByText(/^It would merge its own edits/)).toBeTruthy();
	});

	it('goes where it said it would once it’s approved, and the rule says where it’s from', async () => {
		await enter();
		press(await card(), 'Approve rule');
		await waitFor(() => expect(names()[7]).toBe('Pool status'));
		await waitFor(() => expect(said()).toEqual(['“Pool status” added as rule 8.']));
		const row = (await screen.findByRole('button', { name: 'More for “Pool status”' })).closest('li')!;
		await waitFor(() => expect(row.textContent.replace(/\s+/g, ' ')).toMatch(/Suggested in #143 ?, approved by Priya Raman on/));
		expect(row.textContent.replace(/\s+/g, ' ')).toContain('its command is zpool status {name} and it has no container');
		expect(screen.queryByRole('article', { name: /zpool status/ })).toBeNull();
	});

	it('isn’t approved when the rules changed since, but shown again as it is now', async () => {
		await enter();
		const it = await card();
		demo.world.db.policyRules = demo.world.db.policyRules.filter((rule) => rule.id !== 'pol_script');
		press(it, 'Approve rule');
		const why = await within(it).findByRole('alert');
		expect(why.textContent).toContain('The rules changed since this was shown. Look at it again before you approve it.');
		expect(names()).not.toContain('Pool status');
		// What asked is gone, and what's left denies it.
		expect(within(it).getByText(/^The rule “Nothing dangerous” denies this/)).toBeTruthy();
		press(it, /^Approve rule/);
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(names()).not.toContain('Pool status');
		expect(said()).toEqual(['There’s no place for it in the list of rules now.']);
	});

	it('says who was faster', async () => {
		await enter();
		const it = await card();
		const stored = demo.world.db.suggestions.find((s) => s.id === 'tcl_143_rule')!;
		demo.world.db.suggestions = demo.world.db.suggestions.map((s) =>
			s === stored ? { ...s, answer: { state: 'declined', decidedBy: 'usr_tom', decidedAt: demo.world.now() } } : s
		);
		press(it, 'Approve rule');
		await waitFor(() => expect(said()).toEqual(['Tom Okafor already declined this rule.']));
		expect(screen.queryByRole('article', { name: /zpool status/ })).toBeNull();
	});

	it('is declined with a reason, which stays with it', async () => {
		await enter();
		const it = await card();
		press(it, 'Decline');
		await fireEvent.input(await within(it).findByLabelText('Tell the responder why (optional)'), {
			target: { value: 'I want to see these.' }
		});
		press(it, 'Decline it');
		await waitFor(() => expect(said()[0]).toMatch(/^Declined\./));
		expect(names()).not.toContain('Pool status');
		await waitFor(() => expect(screen.queryByRole('article', { name: /zpool status/ })).toBeNull());
		expect(screen.getByText(/^Priya Raman declined it on .+: “I want to see these\.”$/)).toBeTruthy();
	});

	it('can only be read by everybody else', async () => {
		await enter('usr_tom');
		const it = await card();
		expect(within(it).getByText(/^Only an admin can answer this, until \d+ \w+\./)).toBeTruthy();
		expect(within(it).queryAllByRole('button')).toEqual([]);
	});

	it('comes as text for a file where the rules do', async () => {
		await enter(undefined, (world) => {
			world.db.policyRules = world.db.policyRules.map((rule) => ({ ...rule, managed: true }));
		});
		const it = await card();
		expect(it.textContent.replace(/\s+/g, ' ')).toMatch(
			/Put this under policyRules ?, directly above “Scripts on atlas need a person” and below “Hands off mail”\./
		);
		expect(within(it).getByRole('region', { name: 'Rule for your config file' }).textContent).toMatch(
			/^ {2}- name: Pool status\n/
		);
		expect(within(it).queryByRole('button', { name: /^Approve/ })).toBeNull();
		expect(within(it).queryByRole('button', { name: 'Change it first' })).toBeNull();
		expect(within(it).getByRole('button', { name: 'Decline' })).toBeTruthy();
	});

	it('shows hidden characters, whoever wrote them', async () => {
		demo = await signInToDemo();
		answersWith(() => ({ claims: { needed: 'Only \u202edaer' }, words: 'Run “a\u200bb” on atlas' }));
		render(PolicyPage);
		const [it] = await screen.findAllByRole('article', { name: 'Run “a\\u{200b}b” on atlas' });
		expect(within(it!).getByText(/Only \\u\{202e\}daer/)).toBeTruthy();
	});

	it('says which other agent it’s from, on the card and in its claims', async () => {
		demo = await signInToDemo();
		answersWith(() => ({ client: 'Laptop\u200bagent' }));
		render(PolicyPage);
		const it = await card();
		expect(it.textContent.replace(/\s+/g, ' ')).toMatch(
			/^The connected agent “Laptop\\u\{200b\}agent” suggests “Pool status” in #143/
		);
		expect(within(it).getAllByText('“Laptop\\u{200b}agent” says:')).toHaveLength(3);
		expect(it.textContent).not.toContain('The responder');
		press(it, 'Decline');
		await within(it).findByLabelText('Tell it why (optional)');
	});

	it('keeps what was approved, and says what became of the rule since', async () => {
		await enter();
		press(await card(), 'Approve rule');
		await waitFor(() => expect(names()[7]).toBe('Pool status'));
		const history = async (since: RegExp) => {
			const line = await screen.findByText(since, {}, { timeout: 4_000 });
			return line.closest('details')!;
		};
		const { db } = demo.world;
		const change = (it: object) => {
			db.policyRules = db.policyRules.map((rule) => (rule.name === 'Pool status' ? { ...rule, ...it } : rule));
			demo.world.publish('settings.changed');
		};
		await history(/^Priya Raman approved it on \d+ \w+\.$/);
		change({ tools: ['docker_restart'], args: {}, maxPerIncident: null });
		const entry = await history(/^Priya Raman approved it on .+\. The rule was changed since\.$/);
		within(entry).getByText('Pool status').click();
		await within(entry).findByText(/^Run “zpool status …” on atlas, up to 5 times per incident, without asking$/);
		const row = screen.getByRole('button', { name: 'More for “Pool status”' }).closest('li')!;
		expect(row.textContent.replace(/\s+/g, ' ')).toMatch(/approved by Priya Raman on \d+ \w+, and changed since\./);
		change({ enabled: false });
		await history(/The rule is switched off now\.$/);
		db.policyRules = db.policyRules.filter((rule) => rule.name !== 'Pool status');
		demo.world.publish('settings.changed');
		await history(/The rule was removed since\.$/);
	}, 15_000);

	it('that’s over has no place, and nothing to press', async () => {
		demo = await signInToDemo();
		// The server has null there.
		answersWith((it) => ({ state: 'expired', place: null, until: it.suggestedAt, decidedAt: undefined }));
		render(PolicyPage);
		await screen.findByText('Suggested rules that were answered lately');
		expect(screen.queryByRole('heading', { name: 'Suggested rules' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Approve rule' })).toBeNull();
		expect(screen.getAllByText(/^Nobody answered by/).length).toBeGreaterThan(0);
	});
});

describe('changing a suggested rule first', () => {
	const open = async () => {
		press(await card(), 'Change it first');
		const dialog = await screen.findByRole('dialog', { name: 'Change “Pool status” first' });
		await within(dialog).findByLabelText('Name');
		return dialog;
	};

	it('starts from what was suggested, keeps the empty pattern, and adds what the admin made of it', async () => {
		await enter();
		const dialog = await open();
		expect(within(dialog).getByLabelText('Argument 2')).toHaveProperty('value', 'container');
		expect(within(dialog).getByLabelText('Pattern 2')).toHaveProperty('value', '');
		await fireEvent.input(within(dialog).getByLabelText(/^How often before it asks/), { target: { value: '2' } });
		press(dialog, 'Approve rule');
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		expect(demo.world.db.policyRules[7]).toMatchObject({
			...{ name: 'Pool status', maxPerIncident: 2, effect: 'allow' },
			args: { command: 'zpool status [A-Za-z0-9_][A-Za-z0-9_.:@+-]*', container: '' }
		});
		expect(demo.world.db.suggestions.find((s) => s.id === 'tcl_143_rule')!.answer).toMatchObject({ edited: true });
	});

	it('says in the server’s words what’s wrong with it, and keeps what was written', async () => {
		await enter();
		const dialog = await open();
		await fireEvent.input(within(dialog).getByLabelText('Name'), { target: { value: 'Pools, mine' } });
		(within(dialog).getByRole('radio', { name: /^Ask first/ }) as HTMLInputElement).click();
		press(dialog, 'Approve rule');
		await within(dialog).findByText(/^Approving a suggestion adds a rule that allows\./);
		expect(within(dialog).getByLabelText('Name')).toHaveProperty('value', 'Pools, mine');
		expect(names()).not.toContain('Pools, mine');
	});

	it('goes on after the rules changed meanwhile, once the form has shown how things are now', async () => {
		await enter();
		const dialog = await open();
		await fireEvent.input(within(dialog).getByLabelText('Name'), { target: { value: 'Pools, mine' } });
		expect(within(dialog).queryByText('How it is now')).toBeNull();
		// What was narrower and decided first is gone, so the rule would mean more than the card said.
		demo.world.db.policyRules = demo.world.db.policyRules.filter((rule) => rule.id !== 'pol_mail');
		demo.world.db.settings.responder.mode = 'observe';
		press(dialog, 'Approve rule');
		await within(dialog).findByText(/^The rules changed since this was shown\./);
		expect(names()).not.toContain('Pools, mine');
		const now = within(dialog).getByText('How it is now').closest('[role=alert]')!.textContent;
		expect(now).toContain('It becomes rule 7, directly above “Scripts on atlas need a person”.');
		expect(now).not.toContain('Hands off mail');
		expect(now).toContain('The responder is in observe mode');
		press(dialog, 'Approve rule');
		await waitFor(() => expect(names()[6]).toBe('Pools, mine'));
	});

	it('says how it is for the rule in the form, and once more after another change of it', async () => {
		await enter();
		const dialog = await open();
		demo.world.db.policyRules = demo.world.db.policyRules.filter((rule) => rule.id !== 'pol_mail');
		press(dialog, 'Approve rule');
		await within(dialog).findByText(/^The rules changed since this was shown\./);
		const now = () => within(dialog).getByText('How it is now').closest('[role=alert]')!.textContent;
		expect(now()).toContain('It becomes rule 7');
		const hosts = within(dialog).getByLabelText(/^Hosts/);
		await fireEvent.input(hosts, { target: { value: 'juno' } });
		await fireEvent.keyDown(hosts, { key: 'Enter' });
		press(dialog, 'Approve rule');
		await within(dialog).findByText(/^You changed the rule again\./);
		expect(now()).toContain('The rule “Nothing dangerous” denies this');
		expect(names()).not.toContain('Pool status');
	});

	it('shows nothing about the rules when it’s only the form that’s wrong', async () => {
		await enter();
		const dialog = await open();
		const hosts = within(dialog).getByLabelText(/^Hosts/);
		await fireEvent.input(hosts, { target: { value: 'juno' } });
		await fireEvent.keyDown(hosts, { key: 'Enter' });
		press(dialog, 'Approve rule');
		await within(dialog).findByText(/^The rule “Nothing dangerous” denies this/);
		expect(within(dialog).queryByText('How it is now')).toBeNull();
	});

	it('doesn’t take a change for seen that only the page behind the form has shown', async () => {
		await enter();
		const it = await card();
		const dialog = await open();
		demo.world.db.policyRules = demo.world.db.policyRules.filter((rule) => rule.id !== 'pol_mail');
		demo.world.publish('settings.changed');
		await waitFor(() => expect(it.textContent).toContain('It becomes rule 7'), { timeout: 4_000 });
		press(dialog, 'Approve rule');
		await within(dialog).findByText(/^The rules changed since this was shown\./);
		expect(names()).not.toContain('Pool status');
		expect(within(dialog).getByText(/^It becomes rule 7, directly above/)).toBeTruthy();
	});

	it('doesn’t lose the form when somebody else answers', async () => {
		await enter();
		const dialog = await open();
		await fireEvent.input(within(dialog).getByLabelText('Name'), { target: { value: 'Mine' } });
		const { db } = demo.world;
		db.suggestions = db.suggestions.map((s) =>
			s.id === 'tcl_143_rule' ? { ...s, answer: { state: 'approved', decidedBy: 'usr_tom', decidedAt: demo.world.now() } } : s
		);
		demo.world.publish('settings.changed');
		await waitFor(() => expect(screen.queryByRole('article', { name: /zpool status/, hidden: true })).toBeNull(), {
			timeout: 4_000
		});
		press(dialog, 'Approve rule');
		await within(dialog).findByText('Tom Okafor already approved this rule.');
		expect(within(dialog).getByLabelText('Name')).toHaveProperty('value', 'Mine');
	});
});

describe('the form for a rule', () => {
	it('says when a rule would still ask', async () => {
		await enter();
		(await screen.findByRole('button', { name: 'Add a rule' })).click();
		const dialog = await screen.findByRole('dialog', { name: 'Add a rule' });
		expect(within(dialog).queryByText(/^It still asks/)).toBeNull();
		(within(dialog).getByRole('radio', { name: /^Let it/ }) as HTMLInputElement).click();
		const tools = within(dialog).getByLabelText(/^Tools/);
		await fireEvent.input(tools, { target: { value: 'run_command' } });
		await fireEvent.keyDown(tools, { key: 'Enter' });
		await within(dialog).findByText(
			'It still asks for run_command. Say the hosts, command and container. Leave a pattern empty for “not given, or empty”.'
		);
	});
});
