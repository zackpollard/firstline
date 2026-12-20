import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ApiError } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { toast } from '#lib/ui/index.ts';
import PolicyPage from '../../routes/(app)/responder/policy/+page.svelte';
import { signInToDemo } from '../../test-helpers.ts';
import ChannelList from './ChannelList.svelte';
import PeopleTestForm from './PeopleTestForm.svelte';
import RotaPlanner from './RotaPlanner.svelte';
import { saveSettings, withSpokenLimits } from './settings.ts';

const said = () => toast.list.map((t) => t.text);

beforeEach(() => {
	toast.list = [];
	vi.stubGlobal('isSecureContext', false); // jsdom lacks it, and has no push to offer anyway.
});
afterEach(() => {
	cleanup();
	live.stop();
});

describe('channels', () => {
	it('builds the form from the kind, puts errors on their fields, and sends only what was filled in', async () => {
		const demo = await signInToDemo('usr_tom');
		render(ChannelList, { userId: 'usr_tom', self: true });
		await waitFor(() => expect(screen.getByRole('button', { name: 'Add a channel' })).toHaveProperty('disabled', false));
		screen.getByRole('button', { name: 'Add a channel' }).click();
		const dialog = await screen.findByRole('dialog');
		within(dialog).getByRole('button', { name: /^ntfy/ }).click();

		const topic = await within(dialog).findByLabelText('Topic');
		expect(within(dialog).getByLabelText(/^Server/)).toHaveProperty('value', 'https://ntfy.sh');
		await fireEvent.input(topic, { target: { value: 'two words' } });
		const requests = vi.spyOn(globalThis, 'fetch');
		within(dialog).getByRole('button', { name: 'Add channel' }).click();
		await within(dialog).findByText('Use letters, digits, underscores or hyphens.');
		expect(topic.getAttribute('aria-invalid')).toBe('true');
		const sent = requests.mock.calls.map(([request]) => request as Request).find((r) => r.method === 'POST')!;
		expect(sent.url).toContain('/users/usr_tom/channels');

		await fireEvent.input(topic, { target: { value: 'alerts' } });
		within(dialog).getByRole('button', { name: 'Add channel' }).click();
		await waitFor(() => expect(said()).toEqual(['ntfy added.']));
		expect(demo.world.db.channels.at(-1)).toMatchObject({ kind: 'ntfy', userId: 'usr_tom', enabled: true });
		demo.stop();
	});

	it('says which test failed and why, and marks the channel', async () => {
		const demo = await signInToDemo('usr_tom');
		render(ChannelList, { userId: 'usr_tom', self: true });
		const row = (await screen.findByText('Telegram')).closest('li')!;
		within(row).getByRole('button', { name: 'Send a test' }).click();
		await waitFor(() => expect(said()).toEqual(['The test through Telegram failed. Telegram answered 403.']), { timeout: 3_000 });
		demo.stop();
	});
});

describe('the policy editor', () => {
	it('moves a rule, and puts it back', async () => {
		const demo = await signInToDemo();
		const order = () => demo.world.db.policyRules.map((r) => r.name);
		const before = order();
		render(PolicyPage);
		(await screen.findByRole('button', { name: 'Move “Restarts, a few times” up' })).click();
		await waitFor(() => expect(order()[3]).toBe('Restarts, a few times'));
		await waitFor(() => expect(said()).toEqual(['“Restarts, a few times” is rule 4 now.']));
		toast.list[0]!.action!.run();
		await waitFor(() => expect(order()).toEqual(before));
		// Rules that nobody touched keep everything that was set on them.
		expect(demo.world.db.policyRules[2]).toMatchObject({
			args: { quota: '[1-9][0-9]G' },
			autonomousEffect: 'allow',
			enabled: false
		});
		demo.stop();
	});

	it('says what would happen and which rule decides, until something it depends on changes', async () => {
		const demo = await signInToDemo();
		render(PolicyPage);
		await fireEvent.input(await screen.findByLabelText('If it used'), { target: { value: 'compose_up' } });
		await fireEvent.pointerUp(await screen.findByRole('option', { name: /compose_up/ }));
		await fireEvent.change(await screen.findByLabelText('On host'), { target: { value: 'atlas' } });
		screen.getByRole('button', { name: 'See what would happen' }).click();
		await waitFor(() => expect(screen.getByLabelText('project').getAttribute('aria-invalid')).toBe('true'));
		await fireEvent.input(screen.getByLabelText('project'), { target: { value: '/srv/films' } });
		screen.getByRole('button', { name: 'See what would happen' }).click();
		await screen.findByText('It would ask first');
		expect(screen.getByText('This one decides').closest('li')!.textContent).toContain('Changes need a person');

		(screen.getByRole('switch', { name: 'Use “Changes need a person”' }) as HTMLInputElement).click();
		await waitFor(() => expect(screen.queryByText('It would ask first')).toBeNull());
		expect(screen.queryByText('This one decides')).toBeNull();
		demo.stop();
	});

	it('undoes only the one change, and refuses to save a rule that has gone or changed', async () => {
		const demo = await signInToDemo();
		const rule = (name: string) => demo.world.db.policyRules.find((r) => r.name === name);
		render(PolicyPage);
		(await screen.findByRole('button', { name: 'Move “Restarts, a few times” up' })).click();
		await waitFor(() => expect(said()).toHaveLength(1));
		(screen.getByRole('switch', { name: 'Use “Hands off mail”' }) as HTMLInputElement).click();
		await waitFor(() => expect(rule('Hands off mail')?.enabled).toBe(false));
		toast.list[0]!.action!.run();
		await waitFor(() => expect(rule('Restarts, a few times')?.position).toBe(4));
		expect(rule('Hands off mail')?.enabled).toBe(false);

		(await screen.findByRole('button', { name: 'More for “Nothing dangerous”' })).focus();
		await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
		await fireEvent.click(await screen.findByRole('menuitem', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		demo.world.db.policyRules = demo.world.db.policyRules.filter((r) => r.name !== 'Nothing dangerous');
		within(dialog).getByRole('button', { name: 'Save rule' }).click();
		await within(dialog).findByText('Someone deleted this rule in the meantime.');
		expect(rule('Nothing dangerous')).toBeUndefined();
		demo.stop();
	});

	it('is only to look at for people who aren’t admins, and when the rules come from files', async () => {
		let demo = await signInToDemo('usr_tom');
		render(PolicyPage);
		await screen.findByText('Hands off mail');
		expect(screen.queryByRole('button', { name: /^Move/ })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Add a rule' })).toBeNull();
		demo.stop();
		cleanup();
		live.stop();

		demo = await signInToDemo();
		demo.world.db.policyRules = demo.world.db.policyRules.map((r) => ({ ...r, managed: r.id === 'pol_read' }));
		render(PolicyPage);
		await screen.findByText('This comes from your config files. Change it there.');
		expect(screen.queryByRole('button', { name: /^Move/ })).toBeNull();
		demo.stop();
	});
});

describe('hours and people', () => {
	it('keeps hours while trying out "any time", and stores midnight as the end of the day', async () => {
		const demo = await signInToDemo();
		const send = vi.fn().mockResolvedValue(undefined);
		render(PeopleTestForm, { hours: [{ days: [1], start: '09:00', end: '17:00' }], members: ['usr_tom'], send });
		(screen.getByRole('radio', { name: /^Any time/ }) as HTMLInputElement).click();
		await waitFor(() => expect(screen.queryByLabelText('Until')).toBeNull());
		(screen.getByRole('radio', { name: /^Only in these hours/ }) as HTMLInputElement).click();
		(await screen.findByRole('button', { name: 'Tue' })).click();
		await fireEvent.input(await screen.findByLabelText('Until'), { target: { value: '00:00' } });

		const memberName = (id: string) => demo.world.db.users.find((user) => user.id === id)!.name;
		await screen.findByText(memberName('usr_tom'));
		await fireEvent.change(screen.getByLabelText('Add a person'), { target: { value: 'usr_priya' } });
		(await screen.findByRole('button', { name: `Move ${memberName('usr_priya')} up` })).click();
		screen.getByRole('button', { name: 'Save' }).click();
		await waitFor(() =>
			expect(send).toHaveBeenCalledWith({
				hours: [{ days: [1, 2], start: '09:00', end: '24:00' }],
				members: ['usr_priya', 'usr_tom']
			})
		);
		demo.stop();
	});

	it('offers turns that are still to come for cover, and no others', async () => {
		const demo = await signInToDemo();
		const onpick = vi.fn();
		const rota = demo.world.db.rotas[0]!;
		render(RotaPlanner, { rota, overrides: demo.world.db.rotaOverrides, onpick });
		const turns = await screen.findAllByRole('button', { name: /Arrange cover$/ });
		turns.at(-1)!.click();
		expect(onpick).toHaveBeenCalledOnce();
		for (const [turn] of onpick.mock.calls) expect(turn.to).toBeGreaterThan(Date.now());
		demo.stop();
	});
});

describe('settings', () => {
	it('says limits on time in words', async () => {
		const demo = await signInToDemo();
		const failure = await withSpokenLimits(1, () => saveSettings('correlation', { graceSeconds: 999_999 })).catch(
			(e: ApiError) => e
		);
		expect((failure as ApiError).fields).toEqual({ graceSeconds: 'Choose 1 day at most.' });
		demo.stop();
	});
});
