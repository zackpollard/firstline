import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ApiError } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { session } from '#lib/session.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import PolicyPage from '../../routes/(app)/responder/policy/+page.svelte';
import PersonForm from '../../routes/(app)/settings/people/PersonForm.svelte';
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
	it('offers topics and asks the owner to opt in to approvals', async () => {
		const demo = await signInToDemo('usr_tom');
		render(ChannelList, { userId: 'usr_tom', self: true });
		const add = await screen.findByRole('button', { name: 'Add a channel' });
		await waitFor(() => expect(add).toHaveProperty('disabled', false));
		add.click();
		const dialog = await screen.findByRole('dialog');
		within(dialog)
			.getByRole('button', { name: /^Telegram/ })
			.click();
		const topics = await within(dialog).findByRole('checkbox', { name: /One topic per incident/ });
		const approve = within(dialog).getByRole('checkbox', { name: /Approve from this chat/ });
		expect(topics).toHaveProperty('checked', true);
		expect(within(dialog).getByRole('checkbox', { name: /Every incident/ })).toHaveProperty('checked', false);
		expect(approve).toHaveProperty('checked', false);
		await fireEvent.click(approve);
		expect(approve).toHaveProperty('checked', true);
		expect(within(dialog).getByText(/unlocked phone/)).toBeTruthy();
		demo.stop();
	});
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

	describe('of a linked chat', () => {
		const telegram = 'chn_tom_telegram';
		/** Opens the form on Tom's chat, whose approvals are on, and returns what it sends. */
		async function editing(user = {}) {
			const demo = await signInToDemo('usr_tom');
			demo.world.patch(demo.world.db.users, 'usr_tom', user);
			demo.world.db.passkeys.push({ ...demo.world.db.passkeys[0]!, id: 'pky_tom', userId: 'usr_tom' });
			await session.load(fetch);
			const saved = demo.world.db.channels.find((c) => c.id === telegram)!;
			saved.chatOptions = { topics: 'true', approve: 'true' };
			render(ChannelList, { userId: 'usr_tom', self: true });
			const row = (await screen.findByText('Telegram')).closest('li')!;
			within(row)
				.getByRole('button', { name: /^More|actions/i })
				.click();
			(await screen.findByRole('menuitem', { name: 'Edit' })).click();
			const dialog = within(await screen.findByRole('dialog'));
			const requests = vi.spyOn(globalThis, 'fetch');
			const sent = async () => {
				dialog.getByRole('button', { name: 'Save channel' }).click();
				const put = () => requests.mock.calls.map(([r]) => r as Request).find((r) => r.method === 'PUT');
				await waitFor(() => expect(put()).toBeTruthy());
				await waitFor(() => expect(said()).toEqual(['Telegram saved.']));
				return demo.world.db.channels.find((c) => c.id === telegram)!.chatOptions;
			};
			return { demo, dialog, saved, sent };
		}

		it('leaves approvals alone when only the topics change', async () => {
			const { demo, dialog, saved, sent } = await editing();
			await fireEvent.click(dialog.getByRole('checkbox', { name: /One topic per incident/ }));
			saved.chatOptions = { topics: 'true', approve: 'false' }; // switched off elsewhere since
			expect(await sent()).toEqual({ topics: 'false', everyIncident: 'false', approve: 'false' });
			demo.stop();
		});

		it('says why nobody approves there who uses a passkey for it, and keeps the setting', async () => {
			const { demo, dialog, sent } = await editing({ signsApprovals: true });
			dialog.getByText(/Off while you/);
			expect(dialog.getByRole('link', { name: 'approve with your passkey' }).getAttribute('href')).toBe('/app/me#passkeys');
			expect(dialog.queryByRole('checkbox', { name: /Approve from this chat/ })).toBeNull();
			await fireEvent.click(dialog.getByRole('checkbox', { name: /One topic per incident/ }));
			expect(await sent()).toMatchObject({ topics: 'false', approve: 'true' });
			demo.stop();
		});

		it('asks again whether another chat may approve', async () => {
			const { demo, dialog, sent } = await editing();
			dialog.getByRole('button', { name: 'Enter new ones' }).click();
			await fireEvent.input(await dialog.findByLabelText(/^Bot token/), { target: { value: '1:new' } });
			await fireEvent.input(dialog.getByLabelText(/^Numeric chat ID/), { target: { value: '99' } });
			expect(dialog.getByRole('checkbox', { name: /Approve from this chat/ })).toHaveProperty('checked', false);
			expect(await sent()).toEqual({ topics: 'true', everyIncident: 'false', approve: 'false' });
			demo.stop();
		});
	});

	describe('of a group nobody is linked to', () => {
		const telegram = 'chn_tom_telegram';
		const only = 'Nobody is linked to this chat yet, so only Acknowledge works there.';
		/** Tom's channel as such a group, as the person given sees it. */
		async function group(as: string, managed = false) {
			const demo = await signInToDemo(as);
			const channel = demo.world.db.channels.find((c) => c.id === telegram)!;
			Object.assign(channel, { unlinked: true, managed, lastError: '' });
			render(ChannelList, { userId: 'usr_tom', self: as === 'usr_tom' });
			await screen.findByText(only);
			return demo;
		}

		it.each([
			['added in the console', false],
			['from the config files', true]
		])('links its owner to one %s, without asking for its token', async (_, managed) => {
			const demo = await group('usr_tom', managed);
			const requests = vi.spyOn(globalThis, 'fetch');
			const sent = (method: string) =>
				requests.mock.calls.map(([request]) => request as Request).filter((request) => request.method === method);
			screen.getByRole('button', { name: 'Link my account' }).click();
			const dialog = within(await screen.findByRole('dialog'));
			expect(dialog.getByText(/what you press and write in Telegram counts as yours/)).toBeTruthy();
			dialog.getByRole('button', { name: 'Link my account' }).click();
			await waitFor(() => expect(said()).toEqual(['You are linked to Telegram. Its buttons work for you now.']), {
				timeout: 4_000
			});
			await waitFor(() => expect(screen.queryByText(only)).toBeNull());
			await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
			expect(sent('POST')[0]!.url).toContain('/channels/link');
			expect(sent('PUT')).toHaveLength(1);
			expect(demo.world.db.channels.find((c) => c.id === telegram)).toMatchObject({ name: 'Telegram', managed, enabled: true });
			demo.stop();
		});

		it('leaves linking to its owner', async () => {
			const demo = await group('usr_priya');
			expect(screen.queryByRole('button', { name: 'Link my account' })).toBeNull();
			demo.stop();
		});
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
		expect((await screen.findByText('This one decides')).closest('li')!.textContent).toContain('Changes need a person');

		(screen.getByRole('switch', { name: 'Use “Changes need a person”' }) as HTMLInputElement).click();
		await waitFor(() => expect(screen.queryByText('It would ask first')).toBeNull());
		expect(screen.queryByText('This one decides')).toBeNull();
		demo.stop();
	});

	it('undoes only the one change', async () => {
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
		demo.stop();
	});

	it('keeps what someone is writing when somebody else was faster, and says what saving it would do', async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const rule = (name: string) => db.policyRules.find((r) => r.name === name);
		const theirs = (name: string, changes: object) => {
			db.policyRules = db.policyRules.map((r) => (r.name === name ? { ...r, ...changes } : r));
		};
		render(PolicyPage);
		(await screen.findByRole('button', { name: 'More for “Nothing dangerous”' })).focus();
		await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
		await fireEvent.click(await screen.findByRole('menuitem', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText('Why (optional)'), { target: { value: 'Too risky.' } });
		const save = () =>
			within(dialog)
				.getByRole('button', { name: /^(Save|Add) rule$/ })
				.click();

		theirs('Hands off mail', { enabled: false });
		save();
		await within(dialog).findByText(/^Someone else changed the rules meanwhile/);
		expect(rule('Nothing dangerous')!.reason).toBe('');

		theirs('Nothing dangerous', { effect: 'ask', enabled: false, name: 'Nothing dangerous', reason: 'Theirs.' });
		save();
		await within(dialog).findByText(/Now it says: “It has to ask before running arbitrary commands\.” The reason is: “Theirs\.”/);

		db.policyRules = db.policyRules.filter((r) => r.name !== 'Nothing dangerous');
		save();
		await within(dialog).findByText(/^Someone deleted this rule meanwhile/);
		within(dialog).getByRole('button', { name: 'Add rule' }).click();
		await waitFor(() => expect(rule('Nothing dangerous')).toMatchObject({ effect: 'deny', reason: 'Too risky.', position: 0 }));
		expect(rule('Hands off mail')!.enabled).toBe(false);
		demo.stop();
	});

	it('leaves a rule off that somebody turned off while it was being edited', async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		render(PolicyPage);
		(await screen.findByRole('button', { name: 'More for “Nothing dangerous”' })).focus();
		await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
		await fireEvent.click(await screen.findByRole('menuitem', { name: 'Edit' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText('Why (optional)'), { target: { value: 'Mine.' } });
		db.policyRules = db.policyRules.map((r) => (r.name === 'Nothing dangerous' ? { ...r, enabled: false } : r));
		const save = () => within(dialog).getByRole('button', { name: 'Save rule' }).click();
		save();
		await within(dialog).findByText(/^Someone else changed the rules meanwhile/);
		save();
		await waitFor(() => expect(db.policyRules.at(-1)).toMatchObject({ reason: 'Mine.', enabled: false }));
		demo.stop();
	});

	describe('when a form is closed while it saves, and another one opened', () => {
		const open = async (name: string) => {
			(await screen.findByRole('button', { name: `More for “${name}”` })).focus();
			await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
			await fireEvent.click(await screen.findByRole('menuitem', { name: 'Edit' }));
			return screen.findByRole('dialog', { name: `Edit “${name}”` });
		};
		/** Saves one rule, closes its form before there's an answer, and starts on another. */
		const overlap = async (meanwhile: (demo: Awaited<ReturnType<typeof signInToDemo>>) => void) => {
			const demo = await signInToDemo();
			const answer = globalThis.fetch;
			const waiting: (() => void)[] = [];
			vi.stubGlobal('fetch', async (request: Request) => {
				if (request.method === 'PUT') await new Promise<void>((resolve) => waiting.push(resolve));
				return answer(request);
			});
			render(PolicyPage);
			const first = await open('Nothing dangerous');
			await fireEvent.input(within(first).getByLabelText('Why (optional)'), { target: { value: 'Mine.' } });
			within(first).getByRole('button', { name: 'Save rule' }).click();
			await waitFor(() => expect(waiting).toHaveLength(1));
			within(first).getByRole('button', { name: 'Cancel' }).click();
			await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
			const second = await open('Hands off mail');
			const why = within(second).getByLabelText('Why (optional)');
			await fireEvent.input(why, { target: { value: 'Still writing.' } });
			meanwhile(demo);
			waiting[0]!();
			await waitFor(() => expect(said()).toHaveLength(1));
			await new Promise((resolve) => setTimeout(resolve, 50)); // What closes a form comes after the message.
			expect(screen.getByRole('dialog', { name: 'Edit “Hands off mail”' })).toBe(second);
			expect(within(second).getByRole('button', { name: 'Save rule' })).toBeDefined();
			expect(why).toHaveProperty('value', 'Still writing.');
			return demo;
		};

		it('a late refusal leaves the other form alone, and is still heard', async () => {
			const demo = await overlap(({ world: { db } }) => {
				db.policyRules = db.policyRules.filter((r) => r.name !== 'Nothing dangerous');
			});
			expect(said()[0]).toMatch(/^“Nothing dangerous” wasn't saved\. Someone else changed the rules/);
			demo.stop();
		});

		it('a late success leaves the other form open', async () => {
			const demo = await overlap(() => {});
			expect(said()).toEqual(['“Nothing dangerous” saved.']);
			expect(demo.world.db.policyRules.at(-1)!.reason).toBe('Mine.');
			demo.stop();
		});
	});

	it("doesn't delete a rule that isn't the one that was asked about any more", async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		render(ConfirmHost);
		render(PolicyPage);
		(await screen.findByRole('button', { name: 'More for “Nothing dangerous”' })).focus();
		await fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
		await fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }));
		const asks = await screen.findByRole('alertdialog');
		db.policyRules = db.policyRules.map((r) => (r.name === 'Nothing dangerous' ? { ...r, effect: 'ask' as const } : r));
		const press = () => within(asks).getByRole('button', { name: 'Delete rule' }).click();
		press();
		await within(asks).findByText(/^Someone else changed the rules meanwhile/);
		press();
		await within(asks).findByText(/Close this and look at it before you delete it/);
		expect(db.policyRules.at(-1)!.name).toBe('Nothing dangerous');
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
		await waitFor(() => expect(send).toHaveBeenCalledOnce());
		expect(send.mock.calls[0]![0]).toEqual({
			hours: [{ days: [1, 2], start: '09:00', end: '24:00' }],
			members: ['usr_priya', 'usr_tom']
		});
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

describe('taking the admin role away', () => {
	const demote = async () => {
		const demo = await signInToDemo();
		const { db } = demo.world;
		const user = db.users.find((u) => u.role === 'admin')!;
		db.tokens = [{ ...db.tokens[0]!, name: 'CI deploys', createdBy: user.id, expiresAt: null }];
		const answer = globalThis.fetch;
		let reply = (_: 'list' | 'nothing') => {};
		const held = new Promise<'list' | 'nothing'>((resolve) => (reply = resolve));
		vi.stubGlobal('fetch', async (request: Request) => {
			if (request.url.endsWith('/tokens') && (await held) === 'nothing') return new Response('', { status: 502 });
			return answer(request);
		});
		render(PersonForm, { user, sso: undefined, onsaved: vi.fn(), onclose: vi.fn() });
		(screen.getByRole('radio', { name: /^Responder/ }) as HTMLInputElement).click();
		await screen.findByText(/^Their API tokens stop working, if they have any\. They work again/);
		return { demo, user, reply };
	};

	it('warns about their tokens at once, then says which, also when there are more by then', async () => {
		const { demo, reply } = await demote();
		reply('list');
		await screen.findByText(/^One of their API tokens stops working: CI deploys\./);
		const { db } = demo.world;
		db.tokens = [...db.tokens, { ...db.tokens[0]!, id: 'tok_new', name: 'Laptop' }];
		demo.world.publish('settings.changed');
		await screen.findByText(/^2 of their API tokens stop working: CI deploys and Laptop\./);
		demo.stop();
	});

	it("goes on warning when the list doesn't load", async () => {
		const { demo, reply } = await demote();
		reply('nothing');
		await screen.findByText(/if they have any\. The list of tokens didn't load\./);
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
