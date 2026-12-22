<!-- What's left to do after an import: the jobs have to report here too. The new addresses are only shown now. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { ImportedMonitor } from '#lib/api/index.ts';
	import type { Provider } from '#lib/config/catalog.ts';
	import { plural } from '#lib/format.ts';
	import { Button, CodeBlock, CopyButton, Notice, Section, Sheet, Table } from '#lib/ui/index.ts';
	import PingKey from '../PingKey.svelte';

	let { provider, added }: { provider: Provider; added: readonly ImportedMonitor[] } = $props();

	const jobs = $derived(added.filter((a) => a.url));
	/** Theirs ends in the same ID, so one line is enough to say what to change in all of them. */
	const kept = $derived(jobs.filter((a) => a.url!.includes('/ping/')));
	const fresh = $derived(jobs.filter((a) => !a.url!.includes('/ping/')));
	const before = $derived(kept[0]?.url!.replace(/[^/]+$/, ''));
	const slugs = $derived(kept.some((a) => a.monitor.slug));
	const comparing = $derived(added.filter((a) => a.monitor.comparing).length);

	let pingKey = $state(false);
</script>

{#snippet name({ monitor }: ImportedMonitor)}<span class="font-semibold">{monitor.name}</span>{/snippet}
{#snippet address({ monitor, url }: ImportedMonitor)}
	<span class="flex items-center gap-1">
		<code class="min-w-0 font-mono text-sm wrap-anywhere">{url}</code>
		<CopyButton text={url ?? ''} label="Copy the address of {monitor.name}" />
	</span>
{/snippet}

<div class="space-y-10">
	<Notice tone="ok" title="{plural(added.length, 'monitor')} came in">
		{#if comparing}
			{comparing === added.length ? 'They run' : `${comparing} of them run`} beside {provider.name} now. Compare the two for a week
			or two, so that weekly jobs have run too. Then put them to use.
		{:else}They're muted, as they were before.{/if}
		{#snippet actions()}
			{#if comparing}<Button size="small" href={resolve('signals/monitors/comparing')}>Compare them</Button>{/if}
			<Button size="small" href={resolve('signals/monitors')}>See all monitors</Button>
		{/snippet}
	</Notice>

	{#if fresh.length}
		<Section title="New addresses for these jobs" count={fresh.length}>
			<Notice tone="warn" class="mb-5">
				Copy them now. Firstline won't show them again, though you can always replace one. Have each job call both addresses until
				you've switched over.
			</Notice>
			<Table
				rows={fresh}
				key={(a) => a.monitor.id}
				label="New addresses"
				columns={[
					{ label: 'Job', cell: name },
					{ label: 'Address', cell: address, narrow: 'label' }
				]}
			/>
		</Section>
	{/if}

	{#if before}
		<Section title="Point the jobs here" count={kept.length}>
			<div class="max-w-prose space-y-4">
				<p>
					Their addresses end the same as before. In each job, put this in front of the ID instead of what's there now. Everything
					after the ID, such as /start or an exit code, works here too.
				</p>
				<CodeBlock code={before} label="Start of the address" wrap />
				<p class="text-ink-2">To compare first, have each job call both.</p>
			</div>
			{#if slugs}
				<Notice class="mt-5" title="Do any of them report with a ping key and a slug?">
					Give Firstline the same ping key, and they only need the new host.
					{#snippet actions()}<Button size="small" onclick={() => void (pingKey = true)}>Set the ping key</Button>{/snippet}
				</Notice>
			{/if}
		</Section>
	{/if}
</div>
<Sheet bind:open={pingKey} title="Ping key"><PingKey /></Sheet>
