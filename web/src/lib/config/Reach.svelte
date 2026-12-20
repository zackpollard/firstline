<!-- What a runbook goes with, as things are now: components by name and checks by pattern. -->
<script lang="ts">
	import type { Check, Component, Runbook } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import { Status } from '#lib/ui/index.ts';
	import ComponentLine from './ComponentLine.svelte';
	import { runbookReach } from './runbooks.ts';

	interface Props {
		runbook: Pick<Runbook, 'components' | 'checks'>;
		components: readonly Component[];
		checks: readonly Check[];
	}
	let { runbook, components, checks }: Props = $props();

	const reach = $derived(runbookReach(runbook, components, checks));
	const SHOWN = 12;
</script>

{#if !runbook.components.length && !runbook.checks.length}
	<p class="text-ink-2">Nothing, so the responder never sees it by itself.</p>
{/if}
{#if reach.components.length}
	<ul class="space-y-1.5">
		{#each reach.components as component (component.id)}<li><ComponentLine {component} /></li>{/each}
	</ul>
{/if}
{#if reach.missing.length}
	<p class="mt-2 text-warn-text">
		{reach.missing.join(', ')}: no component has {reach.missing.length === 1 ? 'this short name' : 'these short names'} any more.
	</p>
{/if}
{#if runbook.checks.length}
	<p class="mt-4 text-ink-2">
		Checks named
		{#each runbook.checks as pattern, i (pattern)}{i ? ' or ' : ''}<code
				class="rounded-sm bg-sunken px-1 py-px font-mono text-[0.9em] wrap-anywhere box-decoration-clone"
			>
				{visible(pattern)}
			</code>{/each}{reach.checks.length ? ', now' : ', which matches nothing now'}
	</p>
	<ul class="mt-1.5 space-y-1">
		{#each reach.checks.slice(0, SHOWN) as check (check.id)}
			<li class="flex items-baseline gap-2">
				<Status group="checkState" value={check.state} look="glyph" class="relative top-[0.1em]" />
				<span class="min-w-0 break-words">{visible(check.name)}</span>
			</li>
		{/each}
	</ul>
	{#if reach.checks.length > SHOWN}<p class="mt-1 text-sm text-ink-2">And {reach.checks.length - SHOWN} more.</p>{/if}
{/if}
