<script lang="ts">
	import { untrack } from 'svelte';
	import { refreshAll } from '$app/navigation';
	import { api, call, type User } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { listed } from '#lib/format.ts';
	import { Facts, Field, Form, form, Input, Managed, toast } from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';

	let { user }: { user: User } = $props();

	const name = form(
		untrack(() => ({ name: user.name })),
		async (values) => {
			await call(api.PATCH('/api/v1/me', { body: values }));
			await Promise.all([refreshAll(), shared.users.refresh()]);
			toast.ok('Name saved.');
		}
	);
	/** What the files leave to the person. A password is never in them. */
	const open = $derived([
		...(user.managedFields.name ? [] : ['name']),
		...(user.managedFields.hours ? [] : ['hours']),
		...(user.managedFields.timezone ? [] : ['time zone']),
		...['channels', 'password']
	]);
	const role = { viewer: 'You can look at everything', responder: 'You can work incidents', admin: 'You can change everything' };
</script>

{#snippet managedName()}{user.name} <Managed />{/snippet}

<Facts
	class="mb-5"
	facts={[
		{ label: 'Email', value: user.email },
		{ label: 'Role', value: `${labels.role[user.role]}. ${role[user.role]}.` }
	]}
/>
{#if user.managed}
	<p class="mb-5 text-ink-2">
		Your account comes from the config files. Whoever looks after those decides your email address, your role{user.managedFields
			.name
			? ' and your name'
			: ''}. {open.length ? `You can change your ${listed(open, 5)} here.` : ''}
	</p>
{/if}
{#if user.managedFields.name}
	<Facts facts={[{ label: 'Name', value: managedName }]} />
{:else}
	<Form of={name} look={name.dirty ? 'primary' : 'plain'} submit="Save name">
		<Field name="name" label="Name" help="As others see it, such as in an incident's timeline.">
			<Input autocomplete="name" bind:value={name.values.name} />
		</Field>
	</Form>
{/if}
