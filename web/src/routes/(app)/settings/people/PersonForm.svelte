<!-- Adds a person, or changes one. What config files say about somebody can only be changed there. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type User } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { hoursProblem } from '#lib/people/hours.ts';
	import HoursEditor from '#lib/people/HoursEditor.svelte';
	import { tokensOf, tokensStop } from '#lib/people/tokens.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Choice,
		Facts,
		Field,
		Form,
		form,
		Input,
		invalid,
		localTimezone,
		Managed,
		Notice,
		PasswordInput,
		TimezoneSelect,
		toast
	} from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';

	interface Props {
		user: User | undefined;
		/** The single sign-on provider's name, when there is one. */
		sso: string | undefined;
		onsaved: () => Promise<unknown>;
		onclose: () => void;
	}
	let { user, sso, onsaved, onclose }: Props = $props();

	const draft = form(
		untrack(() => ({
			...{ name: user?.name ?? '', email: user?.email ?? '', role: user?.role ?? ('responder' as User['role']) },
			...{ password: '', timezone: user?.timezone ?? localTimezone, hours: user?.hours ?? [] }
		})),
		async ({ name, email, role, password, timezone, hours }, changed) => {
			if (user) {
				const wrong = hoursProblem(hours);
				if (wrong) throw invalid('hours', wrong);
				// Only what changed: they may be in their own profile at the same time.
				await call(api.PATCH('/api/v1/users/{id}', { params: { path: { id: user.id } }, body: changed }));
				toast.ok(`${name} saved.`);
			} else {
				await call(api.POST('/api/v1/users', { body: { name, email, role, timezone, ...(password && { password }) } }));
				toast.ok(
					password
						? `${name} can sign in now. Firstline sends no invitation, so tell them the address and the password.`
						: `${name} added. They can sign in with ${sso ?? 'single sign-on'}, so tell them the address.`
				);
			}
			await onsaved();
		}
	);
	const files = $derived(user?.managedFields);
	/** These say who can sign in, so they take a recent sign-in. The rest of the form doesn't. */
	const locked = untrack(() => !!user && !user.managed && !session.trusted);
	const tokens = resource(
		(signal) => (untrack(() => user?.role) === 'admin' ? call(api.GET('/api/v1/tokens', { signal })) : Promise.resolve([])),
		{ on: ['settings.changed'] }
	);
	/** What else someone loses with the admin role. */
	const losing = $derived.by(() => {
		if (!user || user.role !== 'admin' || draft.values.role === 'admin') return undefined;
		const any = 'Their API tokens stop working, if they have any.';
		if (tokens.error) return `${any} The list of tokens didn't load.`;
		// Said before it's known which ones, because nothing keeps anybody from saving by then.
		return tokens.data ? tokensStop(tokensOf(user, tokens.data)) : any;
	});
	const roles = [
		{ value: 'viewer' as const, label: 'Viewer', help: 'Sees everything, and changes only their own profile and channels.' },
		{
			value: 'responder' as const,
			label: 'Responder',
			help: 'Also works incidents: approves actions, answers questions, plans maintenance, arranges cover and writes runbooks.'
		},
		{ value: 'admin' as const, label: 'Admin', help: 'Also changes settings, people, rules, hosts and components.' }
	];
</script>

<Form of={draft} submit={user ? 'Save person' : 'Add person'} ondone={onclose} oncancel={onclose}>
	{#if user?.managed}
		<Managed look="notice">This account comes from your config files. You can change what they don't mention.</Managed>
	{/if}
	{#if !files?.name}
		<Field name="name" label="Name"><Input autocomplete="off" bind:value={draft.values.name} /></Field>
	{/if}
	{#if user && locked}
		<div>
			<Facts
				facts={[
					{ label: 'Email address', value: user.email },
					{ label: 'Role', value: labels.role[user.role] }
				]}
			/>
			<Button size="small" class="mt-3" onclick={() => session.signInFor(`#edit-${user.id}`)}>
				Sign in again to change these
			</Button>
		</div>
	{:else if !user?.managed}
		<Field
			name="email"
			label="Email address"
			help={user ? 'They sign in with it.' : 'They sign in with it. It has to match the one their sign-on provider has.'}
		>
			<Input type="email" autocomplete="off" bind:value={draft.values.email} />
		</Field>
		<Field
			name="role"
			label="Role"
			group
			help={user?.roleFromSso
				? `It follows ${sso ?? 'single sign-on'} now. Once you change it here, it no longer does.`
				: undefined}
		>
			<Choice bind:value={draft.values.role} options={roles} />
			{#if losing}
				<Notice tone="warn" live class="mt-4">{losing} They work again if this person becomes an admin again.</Notice>
			{/if}
		</Field>
	{/if}
	{#if user}
		{#if !files?.timezone}
			<Field name="timezone" label="Time zone"><TimezoneSelect bind:value={draft.values.timezone} /></Field>
		{/if}
		{#if !files?.hours}
			<Field
				name="hours"
				label="Pages may reach them"
				group
				help="Urgent pages ignore this. They can change it themselves, in their profile."
			>
				<HoursEditor bind:value={draft.values.hours} theirs />
			</Field>
		{/if}
	{:else}
		<Field
			name="password"
			label="First password"
			optional={!!sso}
			help={sso
				? `Leave it empty if they sign in with ${sso}. Otherwise at least 12 characters, which they can change later.`
				: 'At least 12 characters. They can change it later.'}
		>
			<PasswordInput autocomplete="new-password" bind:value={draft.values.password} />
		</Field>
		<Field name="timezone" label="Time zone"><TimezoneSelect bind:value={draft.values.timezone} /></Field>
	{/if}
</Form>
