<!-- How many monitors still run beside the tool they came from, and how many of them look different there. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call } from '#lib/api/index.ts';
	import { nameOf } from '#lib/config/catalog.ts';
	import { agreement } from '#lib/config/history.ts';
	import { resource } from '#lib/data/index.ts';
	import { listed, plural } from '#lib/format.ts';
	import { Button, Notice } from '#lib/ui/index.ts';

	const comparisons = resource((signal) => call(api.GET('/api/v1/monitors/comparing', { signal })), {
		on: ['check.changed', 'settings.changed'],
		every: 5_000
	});
	const list = $derived(comparisons.data ?? []);
	const tools = $derived(listed([...new Set(list.map((c) => nameOf('importers', c.kind)))]));
	const differ = $derived(list.filter((c) => ['differ', 'alone'].includes(agreement(c))).length);
</script>

{#if list.length}
	<Notice
		tone={differ ? 'warn' : 'work'}
		title="{plural(list.length, 'monitor')} still {list.length === 1 ? 'runs' : 'run'} beside {tools}"
	>
		{differ
			? `${differ} of them ${differ === 1 ? 'looks' : 'look'} different here than in the tool ${differ === 1 ? 'it' : 'they'} came from.`
			: 'So far none of them disagrees.'}
		Until you put them to use, they open no incidents.
		{#snippet actions()}<Button size="small" href={resolve('signals/monitors/comparing')}>Compare them</Button>{/snippet}
	</Notice>
{/if}
