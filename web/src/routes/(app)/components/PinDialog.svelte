<!-- Sets a component's status by hand, until someone takes the pin out again. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type Component } from '#lib/api/index.ts';
	import { Choice, Dialog, Field, Form, form, Textarea, toast } from '#lib/ui/index.ts';
	import { options, word } from '#lib/words.ts';

	let {
		open = $bindable(),
		component,
		ondone
	}: { open: boolean; component: Component; ondone: () => Promise<unknown> } = $props();

	const it = untrack(() =>
		form({ status: component.overrideStatus ?? component.status, reason: component.overrideReason }, async (body) => {
			await call(api.PUT('/api/v1/components/{id}/override', { params: { path: { id: component.id } }, body }));
			toast.ok(`${component.name} is pinned to ${word('componentStatus', body.status).label.toLowerCase()}.`);
			await ondone();
		})
	);
</script>

<Dialog
	bind:open
	title="Pin the status of {component.name}"
	description="It stays like this whatever its checks say, until someone removes the pin."
>
	<Form of={it} submit="Pin status" ondone={() => (open = false)} oncancel={() => (open = false)}>
		<Field name="status" label="Status" group>
			<Choice bind:value={it.values.status} options={options('componentStatus')} />
		</Field>
		{#if component.public}
			<p class="text-ink-2">{component.name} is public, so visitors see the pinned status at once.</p>
		{/if}
		<Field name="reason" label="Why" optional help="Only people who can sign in see this.">
			<Textarea rows={2} bind:value={it.values.reason} />
		</Field>
	</Form>
</Dialog>
