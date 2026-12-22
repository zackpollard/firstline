<!-- What a job said about its last runs. The newest one that failed is open, because that's what people come for. -->
<script lang="ts">
	import type { Monitor, MonitorRun } from '#lib/api/index.ts';
	import { took } from '#lib/config/history.ts';
	import { duration } from '#lib/format.ts';
	import { Button, Elapsed, LogBlock, Status, Time } from '#lib/ui/index.ts';

	let { monitor, runs }: { monitor: Monitor; runs: readonly MonitorRun[] } = $props();

	const FEW = 10;
	let all = $state(false);
	const shown = $derived(all ? runs : runs.slice(0, FEW));
	const newest = $derived(runs[0]);
</script>

{#snippet line(run: MonitorRun)}
	{const length = $derived(took(run))}
	<span class="inline-flex w-[calc(100%-1.5rem)] flex-wrap items-baseline gap-x-4 align-top">
		<Status group="jobState" value={run.state} class="min-w-29" />
		<Time at={run.startedAt ?? run.endedAt!} as="full" />
		<span class="text-ink-2">
			{#if run.state === 'running' && run.startedAt}<Elapsed since={run.startedAt} /> so far{:else if length !== undefined}took {duration(
					length
				)}{/if}{#if run.exitCode}{length === undefined ? '' : ', '}exit code {run.exitCode}{/if}
		</span>
	</span>
{/snippet}

<ul class="divide-y divide-line border-b border-line" aria-label="Runs of {monitor.name}">
	{#each shown as run (run.id)}
		<li>
			{#if run.output}
				<details open={run === newest && (run.state === 'failed' || run.state === 'unfinished')}>
					<summary class="py-2.5 hover:bg-hover/60">{@render line(run)}</summary>
					<div class="pb-4"><LogBlock text={run.output} label="Output of {monitor.name}" error={run.state === 'failed'} /></div>
				</details>
			{:else}
				<div class="py-2.5 pl-[1.1rem]">{@render line(run)}</div>
			{/if}
		</li>
	{/each}
</ul>
{#if runs.length > shown.length}
	<Button class="mt-4" size="small" onclick={() => void (all = true)}>Show all {runs.length}</Button>
{/if}
