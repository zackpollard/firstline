<script lang="ts">
	import Ban from '@lucide/svelte/icons/ban';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { untrack } from 'svelte';
	import { goto, refreshAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, call, type User } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { listed, plural } from '#lib/format.ts';
	import { tokensThatStop } from '#lib/people/tokens.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Checkbox,
		confirm,
		Dialog,
		Field,
		Form,
		form,
		Loadable,
		Managed,
		Menu,
		type MenuItem,
		PageTitle,
		PasswordInput,
		Person,
		Section,
		Table,
		Time,
		toast
	} from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';
	import PersonForm from './PersonForm.svelte';

	const admin = session.can('admin');
	const oncall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })), { on: ['settings.changed'] });
	const signIn = resource((signal) => call(api.GET('/api/v1/auth/options', { signal })));
	const sso = $derived(signIn.data?.oidc ? signIn.data.oidcName : undefined);

	let dialog = $state(false);
	let editing = $state.raw<User>();
	function edit(user: User | undefined) {
		editing = user;
		dialog = true;
	}

	let resetting = $state(false);
	const password = form({ password: '', removePasskeys: false }, async ({ password, removePasskeys }) => {
		const user = editing!;
		const body = { password, ...(removePasskeys && { removePasskeys }) };
		await call(api.PATCH('/api/v1/users/{id}', { params: { path: { id: user.id } }, body }));
		toast.ok(`${user.name} has a new password. Give it to them in person.`);
		await shared.users.refresh();
	});
	function setPassword(user: User) {
		editing = user;
		password.reset({ password: '', removePasskeys: false });
		resetting = true;
	}

	/** Where someone takes part in paging. The server only deletes an account once it's nowhere in there. */
	const uses = (user: User) => [
		...(oncall.data?.rotas ?? [])
			.filter(
				(rota) =>
					rota.members.includes(user.id) || oncall.data?.overrides.some((o) => o.rotaId === rota.id && o.userId === user.id)
			)
			.map((rota) => `the rota ${rota.name}`),
		...(oncall.data?.policies ?? [])
			.filter((policy) => policy.steps.some((step) => step.targets.some((t) => t.id === user.id)))
			.map((policy) => `the escalation policy ${policy.name}`)
	];
	/** The open incidents someone has, which go back to nobody when their account ends. */
	const released = (user: User) => {
		const theirs = (shared.overview.data?.incidents ?? []).filter((i) => i.ownerKind === 'user' && i.ownerId === user.id);
		return theirs.length ? [`Nobody has ${listed(theirs.map((i) => `#${i.number}`))} any more, until someone takes it.`] : [];
	};
	/** Where someone's absence would leave a hole that nobody sees until a page goes out. */
	const gaps = (user: User) => [
		...(oncall.data?.rotas ?? [])
			.filter((rota) => rota.members.includes(user.id))
			.map((rota) => `${user.name}'s turns on the rota ${rota.name} will have nobody. Take them off it first.`),
		...(oncall.data?.policies ?? [])
			.filter((policy) => policy.steps.some((step) => step.targets.some((t) => t.id === user.id)))
			.map((policy) => `The escalation policy “${policy.name}” no longer pages them.`)
	];

	async function change(user: User, body: { disabled: boolean }) {
		await call(api.PATCH('/api/v1/users/{id}', { params: { path: { id: user.id } }, body }));
		toast.ok(body.disabled ? `${user.name} can't sign in any more.` : `${user.name} can sign in again.`);
		await shared.users.refresh();
	}
	async function disable(user: User) {
		const tokens = await tokensThatStop(user);
		return confirm({
			title: `Disable the account of ${user.name}?`,
			effects: [
				"They're signed out everywhere and get no pages. Everything is kept, and you can enable it again.",
				...(tokens ? [`${tokens} They work again once the account does.`] : []),
				...released(user),
				...gaps(user)
			],
			action: 'Disable account',
			danger: true,
			run: () => change(user, { disabled: true })
		});
	}
	const unlink = (user: User) =>
		confirm({
			title: `Remove the link between ${user.name} and ${sso ?? 'single sign-on'}?`,
			body: user.hasPassword
				? 'They can still sign in with their password.'
				: user.passkeys
					? 'They can still sign in with a passkey.'
					: "They have no password, so they can't sign in until you set one or they link it again.",
			action: 'Remove link',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/users/{id}/sso', { params: { path: { id: user.id } } }));
				toast.ok('Link removed.');
				await shared.users.refresh();
			}
		});
	const removePasskeys = (user: User) =>
		confirm({
			title: `Remove ${user.passkeys === 1 ? 'the passkey' : `all ${user.passkeys} passkeys`} of ${user.name}?`,
			effects: [
				"They're signed out everywhere, because whoever has a lost phone has what is signed in on it.",
				...(user.signsApprovals ? ['They approve without a passkey then, until they add one and turn that on again.'] : []),
				user.hasPassword
					? 'They can still sign in with their password.'
					: user.ssoLinked
						? `They can still sign in with ${sso ?? 'single sign-on'}.`
						: "They have no other way to sign in, so they can't until you set a password."
			],
			action: 'Remove passkeys',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/users/{id}/passkeys', { params: { path: { id: user.id } } }));
				toast.ok(`${user.name} has no passkeys any more.`);
				await shared.users.refresh();
			}
		});
	async function remove(user: User) {
		const tokens = await tokensThatStop(user);
		return confirm({
			title: `Delete the account of ${user.name}?`,
			effects: [
				'Their channels are deleted. What they did stays in incidents and the audit log, without their name.',
				...(tokens ? [`${tokens} Whatever uses them needs new ones.`] : []),
				...released(user),
				"This can't be undone. To keep the account, disable it."
			],
			action: 'Delete account',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/users/{id}', { params: { path: { id: user.id } } }));
				toast.ok(`The account of ${user.name} is deleted.`);
				await shared.users.refresh();
			}
		});
	}

	/**
	 * What takes a recent sign-in, by what the address has behind the `#` after signing in again for it. Each of them
	 * is still a question or a form, because anybody can make such a link.
	 */
	const begun = { password: setPassword, passkeys: removePasskeys, disable, unlink, edit };
	const begin = (what: keyof typeof begun, user: User) =>
		session.trusted ? begun[what](user) : session.signInFor(`#${what}-${user.id}`);
	function add() {
		if (session.trusted) edit(undefined);
		else session.signInFor('#add');
	}
	let arrived = false;
	$effect(() => {
		const users = shared.users.data;
		if (arrived || !users || !admin) return;
		arrived = true;
		untrack(() => {
			const { hash } = page.url;
			if (!hash) return;
			void goto(resolve('settings/people'), { replace: true, shallow: true }); // Once is enough, also after a reload.
			const [, what = '', id] = /^#(\w+?)(?:-(.+))?$/.exec(hash) ?? [];
			const user = users.find((u) => u.id === id);
			if (what === 'add') edit(undefined);
			else if (user && Object.hasOwn(begun, what)) void begun[what as keyof typeof begun](user);
		});
	});

	const signsInAsAdmin = (user: User) => user.role === 'admin' && !user.disabled && (user.hasPassword || user.ssoLinked);
	const onlyAdmin = (user: User) =>
		signsInAsAdmin(user) &&
		(shared.users.data ?? []).filter(signsInAsAdmin).length === 1 &&
		"It's the only admin who can sign in";

	/** What's left to change here about an account, when config files say some of it. */
	const editable = ({ managed, managedFields: files }: User) => !managed || !(files.name && files.timezone && files.hours);
	const items = (user: User): (MenuItem | 'line')[] => [
		{ label: 'Channels', href: `${resolve('on-call/channels')}#${user.id}` },
		...(editable(user) ? [{ label: 'Edit', icon: Pencil, run: () => edit(user) }] : []),
		user.id === session.user.id
			? { label: 'Change your password', icon: KeyRound, href: `${resolve('me')}#password` }
			: { label: 'Set a new password', icon: KeyRound, run: () => begin('password', user) },
		...(!user.passkeys
			? []
			: user.id === session.user.id
				? [{ label: 'Your passkeys', href: `${resolve('me')}#passkeys` }]
				: [{ label: 'Remove passkeys', run: () => begin('passkeys', user) }]),
		// The rest of an account from the config files is decided there.
		...(user.managed
			? []
			: [
					...(user.ssoLinked ? [{ label: `Remove the ${sso ?? 'sign-on'} link`, run: () => begin('unlink', user) }] : []),
					'line' as const,
					user.disabled
						? { label: 'Enable', run: () => (session.trusted ? change(user, { disabled: false }) : session.signInFor()) }
						: { label: 'Disable', icon: Ban, blocked: onlyAdmin(user), run: () => begin('disable', user) },
					{
						label: 'Delete',
						icon: Trash2,
						danger: true,
						blocked: onlyAdmin(user) || (uses(user).length > 0 && `Take them out of ${listed(uses(user))} first`),
						run: () => remove(user)
					}
				])
	];
	const ways = (user: User) =>
		[
			user.hasPassword && 'Password',
			user.ssoLinked && (sso ?? 'Single sign-on'),
			user.passkeys && plural(user.passkeys, 'passkey') + (user.signsApprovals ? ', asked before approving' : '')
		].filter((way) => !!way) as string[];

	/** Whose way in doesn't fit the provider, by name. It never tells Firstline who left, and it can be down. */
	const linked = $derived((shared.users.data ?? []).filter((user) => admin && user.ssoLinked && !user.disabled));
	const namesOf = (users: User[]) => users.length > 0 && listed(users.map((user) => user.name));
	const around = $derived(namesOf(linked.filter((user) => user.hasPassword || user.passkeys)));
	const onlyThere = $derived(namesOf(linked.filter((user) => user.role === 'admin' && !user.hasPassword && !user.passkeys)));
</script>

{#snippet who(user: User)}
	<div class="max-w-full">
		<span class="font-semibold"><Person id={user.id} /></span>
		{#if user.id === session.user.id}<span class="text-ink-2">you</span>{/if}
		{#if user.disabled}<span class="ml-1 rounded-sm bg-sunken px-1.5 py-0.5 text-sm text-ink-2">Disabled</span>{/if}
		{#if user.managed}<span class="ml-1"><Managed /></span>{/if}
		<span class="block text-sm font-normal break-all text-ink-2">{user.email}</span>
	</div>
{/snippet}
{#snippet role(user: User)}
	{labels.role[user.role]}{#if user.roleFromSso && !user.managed}<span class="block text-sm text-ink-2">
			from {sso ?? 'single sign-on'}
		</span>{/if}
{/snippet}
{#snippet signsIn(user: User)}{listed(ways(user)) || "Can't yet"}{/snippet}
{#snippet last(user: User)}{#if user.lastLoginAt}<Time at={user.lastLoginAt} />{:else}<span class="text-ink-2">
			Never
		</span>{/if}{/snippet}
{#snippet more(user: User)}<Menu label="More for {user.name}" items={items(user)} />{/snippet}

<PageTitle title="People · Settings" />
<Loadable from={shared.users}>
	{#snippet children(users)}
		<Section
			title="People"
			count={users.length}
			help={admin ? 'Everyone with an account.' : 'Everyone with an account. Only an admin can change this.'}
		>
			{#snippet actions()}{#if admin}<Button look="primary" icon={Plus} onclick={add}>Add a person</Button>{/if}{/snippet}
			<Table
				label="People"
				rows={users}
				key={(u) => u.id}
				dimmed={(u) => u.disabled}
				{...admin && { actions: more }}
				columns={[
					{ label: 'Name', cell: who, sort: (u) => u.name },
					{ label: 'Role', cell: role, sort: (u) => u.role },
					{ label: 'Signs in with', cell: signsIn },
					{ label: 'Last signed in', cell: last, sort: (u) => u.lastLoginAt ?? '' }
				]}
			/>
			{#if onlyThere}
				<p class="mt-3 text-ink-2">
					Admins who can't sign in while {sso ?? 'single sign-on'} is down: {onlyThere}. A passkey in their profile fixes that.
				</p>
			{/if}
			{#if around}
				<p class="mt-3 text-ink-2">
					Can also sign in without {sso ?? 'single sign-on'}: {around}. If they leave or change groups there, change it here too.
				</p>
			{/if}
		</Section>
	{/snippet}
</Loadable>

<Dialog bind:open={dialog} title={editing ? `Edit ${editing.name}` : 'Add a person'}>
	<PersonForm
		user={editing}
		{sso}
		onsaved={() => Promise.all([shared.users.refresh(), editing?.id === session.user.id && refreshAll()])}
		onclose={() => (dialog = false)}
	/>
</Dialog>
<Dialog
	bind:open={resetting}
	title="Set a new password for {editing?.name}"
	description="The old one stops working, and they're signed out everywhere."
>
	<Form of={password} submit="Set password" ondone={() => (resetting = false)} oncancel={() => (resetting = false)}>
		<Field name="password" label="New password" help="At least 12 characters. They can change it in their profile.">
			<PasswordInput autocomplete="new-password" bind:value={password.values.password} />
		</Field>
		{#if editing?.passkeys}
			<div>
				<p>
					They also have {plural(editing.passkeys, 'passkey')}, which {editing.passkeys === 1 ? 'keeps' : 'keep'} working.
				</p>
				<Checkbox
					class="mt-2"
					label={editing.passkeys === 1 ? 'Remove it too' : 'Remove them too'}
					help="If it's lost, or you don't trust it."
					bind:checked={password.values.removePasskeys}
				/>
			</div>
		{/if}
	</Form>
</Dialog>
