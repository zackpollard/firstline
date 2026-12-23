<!-- What a job has to do to be heard. The address is only here right after it was made. -->
<script lang="ts">
	import type { Monitor } from '#lib/api/index.ts';
	import { whenItFires, monitorValues } from '#lib/config/monitors.ts';
	import { heartbeatSetup, heartbeatWays, NO_ADDRESS, NO_KEY, pingAddress } from '#lib/config/setup.ts';
	import Steps from '#lib/config/Steps.svelte';
	import { Button, Glyph, Notice, Time } from '#lib/ui/index.ts';

	interface Props {
		monitor: Monitor;
		url?: string | undefined;
		/** When it last reported before this address was made, because that went to an older one. */
		before?: string | null | undefined;
		refresh: () => Promise<unknown>;
		onreplace: () => unknown;
		onclose: () => void;
	}
	let { monitor, url, before = null, refresh, onreplace, onclose }: Props = $props();
	/** A file or the job's first report can make a heartbeat that only has a slug. A file needs no token then either. */
	const byKey = $derived(!url && !!monitor.slug && (monitor.managed || !monitor.tokenHint));
	const heard = $derived(monitor.lastRunAt && (!url || monitor.lastRunAt !== before) ? monitor.lastRunAt : undefined);
</script>

<div class="space-y-7">
	{#if url}
		<Notice tone="warn" title="Copy the address before you close this">
			It works like a password. Firstline keeps only a fingerprint, so it can't show it again. If it gets lost, you can replace
			it.
		</Notice>
	{:else if byKey}
		<Notice title="It reports with the ping key">
			Wherever it says {NO_KEY}, use the key that your jobs share.
			{monitor.tokenHint
				? `It also has an address of its own, which ends in ${monitor.tokenHint}.`
				: 'It has no address of its own.'}
		</Notice>
	{:else if !monitor.tokenHint}
		<Notice title="It has no address yet">
			Give it one, or a slug to report with the ping key.
			{#snippet actions()}<Button size="small" needs="admin" onclick={() => void onreplace()}>
					Give it an address
				</Button>{/snippet}
		</Notice>
	{:else if monitor.managed}
		<Notice title="Its address is in your config files">
			Wherever it says {NO_ADDRESS}, use the one with the token from there.
		</Notice>
	{:else}
		<Notice title="The address was only shown once">
			Wherever it says {NO_ADDRESS}, use the one you copied then. It ends in {monitor.tokenHint}.
			{#snippet actions()}<Button size="small" needs="admin" onclick={() => void onreplace()}>
					Replace the address
				</Button>{/snippet}
		</Notice>
	{/if}
	<Steps steps={heartbeatSetup(byKey ? pingAddress(monitor.slug) : url, monitor.config)} choice />

	{#if monitor.config.ignoreUnfinished}
		<Notice title="It doesn't fire for a run that never finishes">
			Heartbeats made with 0.10.0 or older begin like that, because a run may take longer than they may be late by.
			{monitor.managed
				? 'To have it fire, set ignoreUnfinished: false under its config in your files.'
				: 'To have it fire, choose Edit and look under More options.'}
		</Notice>
	{/if}

	<section class="border-t-2 border-ink pt-3">
		<h3 class="text-xl">What can go after the address</h3>
		<dl class="mt-2 divide-y divide-line border-y border-line">
			{#each heartbeatWays(monitor.config) as { path, does } (path)}
				<div class="grid gap-x-4 py-2 sm:grid-cols-[8rem_minmax(0,1fr)]">
					<dt class="font-mono text-sm leading-[1.7]">{path}</dt>
					<dd class="text-ink-2">{does}</dd>
				</div>
			{/each}
		</dl>
		{#if monitor.slug && !byKey}
			<p class="mt-3">
				The job can also use the ping key: <code class="font-mono text-sm break-all">
					{pingAddress(monitor.slug)}
				</code>
			</p>
		{/if}
	</section>

	<div role="status" class="flex flex-wrap items-center gap-x-4 gap-y-2 bg-surface px-4 py-3">
		{#if heard}
			<p class="flex items-center gap-2.5 font-semibold"><Glyph shape="ok" class="text-ok" />Heard from {monitor.name}</p>
			<Time at={heard} />
		{:else}
			<p class="flex items-center gap-2.5 font-semibold">
				<Glyph shape="live" class="text-work" />Waiting for the first report from {monitor.name}
			</p>
			<Button size="small" onclick={refresh}>Look again</Button>
		{/if}
	</div>
	<p>{whenItFires(monitorValues(monitor))}</p>
	<Button look="primary" onclick={onclose}>Done</Button>
</div>
