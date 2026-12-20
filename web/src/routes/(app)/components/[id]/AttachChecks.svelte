<!-- Gives a component checks, starting with those that have none and look like they're about it. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { api, call, type Component, type Source } from '#lib/api/index.ts';
	import { likelyComponent } from '#lib/config/checks.ts';
	import { loadChecks } from '#lib/config/load.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { plural, visible } from '#lib/format.ts';
	import { Dialog, Field, Form, form, Loadable, Picker, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		component: Component;
		sources: readonly Source[];
		ondone: () => Promise<unknown>;
	}
	let { open = $bindable(), component, sources, ondone }: Props = $props();

	const checks = loadChecks();
	const others = $derived(
		(checks.data ?? [])
			.filter((c) => c.componentId !== component.id && !c.managed)
			.toSorted((a, b) => Number(!!a.componentId) - Number(!!b.componentId))
	);
	const likely = $derived(
		others.filter((c) => !c.componentId && likelyComponent(c, shared.components.data ?? [])?.id === component.id)
	);

	const it = untrack(() =>
		form({ ids: [] as string[] }, async ({ ids }) => {
			await call(api.PATCH('/api/v1/checks', { body: { ids, edit: { componentId: component.id } } }));
			toast.ok(`${plural(ids.length, 'check')} added to ${component.name}.`);
			await ondone();
		})
	);
</script>

<Dialog bind:open title="Add checks to {component.name}" description="While one of them fires, {component.name} isn't fine.">
	<Loadable from={checks} rows={2}>
		{#snippet children(all)}
			{#if all.length}
				<Form of={it} submit="Add checks" ondone={() => (open = false)} oncancel={() => (open = false)}>
					<Field name="ids" label="Checks">
						{#snippet help()}
							{#if likely.some((c) => !it.values.ids.includes(c.id))}
								{plural(likely.length, 'check')} without a component {likely.length === 1 ? 'looks' : 'look'} like {component.name}:
								{likely.map((c) => visible(c.name)).join(', ')}.
								<button
									type="button"
									class="link font-semibold"
									onclick={() => (it.values.ids = [...new Set([...it.values.ids, ...likely.map((c) => c.id)])])}
								>
									Choose {likely.length === 1 ? 'it' : 'them'}
								</button>
							{:else}Those without a component come first. One that has another component moves here.{/if}
						{/snippet}
						<Picker
							multiple
							bind:value={it.values.ids}
							options={others.map((c) => ({
								value: c.id,
								label: visible(c.name),
								help: [
									sources.find((s) => s.id === c.sourceId)?.name,
									c.componentId ? `now ${names.component(c.componentId)}` : 'no component'
								]
									.filter(Boolean)
									.join(', ')
							}))}
						/>
					</Field>
				</Form>
			{:else}
				<p>
					There are no checks yet. <a href={resolve('signals')} class="link">Connect a source</a> such as Uptime Kuma, or
					<a href={resolve('signals/monitors')} class="link">add a monitor</a> that Firstline runs itself.
				</p>
			{/if}
		{/snippet}
	</Loadable>
</Dialog>
