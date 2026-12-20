<!-- Adds a person, or changes what an admin may change about one. The rest is up to them, in their profile. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type User } from '#lib/api/index.ts';
	import { Choice, Field, Form, form, Input, localTimezone, PasswordInput, TimezoneSelect, toast } from '#lib/ui/index.ts';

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
			...{ password: '', timezone: user?.timezone ?? localTimezone }
		})),
		async ({ name, email, role, password, timezone }) => {
			if (user) {
				// Only what changed, because an account from files refuses any change to these.
				const body = { ...(email !== user.email && { email }), ...(role !== user.role && { role }) };
				await call(api.PATCH('/api/v1/users/{id}', { params: { path: { id: user.id } }, body }));
				toast.ok(`${user.name} saved.`);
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
	{#if !user}<Field name="name" label="Name"><Input autocomplete="off" bind:value={draft.values.name} /></Field>{/if}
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
	</Field>
	{#if user}
		<p class="text-ink-2">{user.name} sets the rest in their own profile: name, time zone, hours and password.</p>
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
