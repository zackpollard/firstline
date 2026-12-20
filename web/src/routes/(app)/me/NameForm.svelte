<script lang="ts">
	import { untrack } from 'svelte';
	import { refreshAll } from '$app/navigation';
	import { api, call, type User } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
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
	const role = { viewer: 'You can look at everything', responder: 'You can work incidents', admin: 'You can change everything' };
</script>

<Facts
	class="mb-5"
	facts={[
		{ label: 'Email', value: user.email },
		{ label: 'Role', value: `${labels.role[user.role]}. ${role[user.role]}.` }
	]}
/>
{#if user.managed}
	<Managed look="notice" />
	<p class="mt-3 text-ink-2">You can still change your hours, channels and password here.</p>
{:else}
	<Form of={name} look={name.dirty ? 'primary' : 'plain'} submit="Save name">
		<Field name="name" label="Name" help="As others see it, such as in an incident's timeline.">
			<Input autocomplete="name" bind:value={name.values.name} />
		</Field>
	</Form>
{/if}
