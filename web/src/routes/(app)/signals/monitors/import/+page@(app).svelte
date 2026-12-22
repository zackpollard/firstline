<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import type { ImportedMonitor, Proposal } from '#lib/api/index.ts';
	import { choices, providerOf } from '#lib/config/catalog.ts';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { Choice, PageHeader, Section } from '#lib/ui/index.ts';
	import Added from './Added.svelte';
	import Preview from './Preview.svelte';
	import Source from './Source.svelte';

	const kind = $derived(page.url.searchParams.get('kind') ?? '');
	const provider = $derived(providerOf('importers', kind));
	let found = $state.raw<Proposal[]>();
	let added = $state.raw<ImportedMonitor[]>();

	const top = (what: () => void) => {
		what();
		scrollTo({ top: 0 });
	};
</script>

<PageHeader
	title="Move from another tool"
	lede="Bring in everything at once. It runs beside the other tool until you've compared the two."
	back={{ href: resolve('signals/monitors'), label: 'Monitors' }}
/>
{#if !session.can('admin')}
	<NeedsRole role="admin" what="Bringing in monitors" />
{:else if provider && added}
	<Added {provider} {added} />
{:else if provider && found}
	<Preview {provider} list={found} onadded={(list) => top(() => (added = list))} onback={() => (found = undefined)} />
{:else}
	<div class="space-y-10">
		<Section title="Where are they now?">
			<div class="max-w-xl">
				<Choice
					bind:value={
						() => kind, (next) => void goto(`${resolve('signals/monitors/import')}?kind=${next}`, { replace: true, reset: false })
					}
					options={choices('importers')}
				/>
			</div>
		</Section>
		{#if provider}
			<Section title="Get them from {provider.name}">
				{#key provider.kind}<Source {provider} onfound={(list) => top(() => (found = list))} />{/key}
			</Section>
		{/if}
	</div>
{/if}
