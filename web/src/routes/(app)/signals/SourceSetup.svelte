<!--
  What to do in the other tool, with the address filled in. Right after a source was made, or got a new
  address, it has the real one, and it says so as soon as the first message arrives.
-->
<script lang="ts">
	import type { Source } from '#lib/api/index.ts';
	import { byline, nameOf, providerOf } from '#lib/config/catalog.ts';
	import { NO_ADDRESS, setupFor } from '#lib/config/setup.ts';
	import Steps from '#lib/config/Steps.svelte';
	import { Button, CodeBlock, Markdown, Notice, Time } from '#lib/ui/index.ts';
	import Glyph from '#lib/ui/Glyph.svelte';

	interface Props {
		source: Source;
		/** Only known right after it was made. */
		url?: string | undefined;
		/** When it was last heard from before this address was made, because what came through an older one doesn't count. */
		before?: string | null;
		refresh: () => Promise<unknown>;
		onreplace: () => unknown;
		onclose: () => void;
	}
	let { source, url, before = null, refresh, onreplace, onclose }: Props = $props();

	const by = $derived(byline(providerOf('sources', source.kind)));
	const setup = $derived(setupFor(source.kind, url, source.config));
	const heard = $derived(source.lastSeenAt && (!url || source.lastSeenAt !== before) ? source.lastSeenAt : undefined);
</script>

<div class="space-y-7">
	{#if url}
		<Notice tone="warn" title="Copy the address before you close this">
			It's in the steps below, and it works like a password. Firstline keeps only a fingerprint, so it can't show it again. If it
			gets lost, you can replace it.
		</Notice>
	{:else}
		<Notice title="The address was only shown once">
			Wherever it says {NO_ADDRESS}, use the one you copied then. It ends in {source.tokenHint}.
			{#snippet actions()}<Button size="small" needs="admin" onclick={() => void onreplace()}>
					Replace the address
				</Button>{/snippet}
		</Notice>
	{/if}

	<section aria-label="Steps">
		{#if by}<p class="mb-4 text-sm text-ink-2">{by}, which also wrote these steps.</p>{/if}
		<Steps steps={setup.steps} />
	</section>

	<section class="border-t-2 border-ink pt-3">
		<h3 class="text-xl">Try it</h3>
		<Markdown text={setup.test.say} class="mt-1.5" />
		{#if setup.test.code}<CodeBlock code={setup.test.code.text} label={setup.test.code.label} title wrap class="mt-3" />{/if}
		<div role="status" class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2 bg-surface px-4 py-3">
			{#if heard}
				<p class="flex items-center gap-2.5 font-semibold"><Glyph shape="ok" class="text-ok" />Heard from {source.name}</p>
				<Time at={heard} />
			{:else}
				<p class="flex items-center gap-2.5 font-semibold">
					<Glyph shape="live" class="text-work" />Waiting for the first message from {source.name}
				</p>
				<Button size="small" onclick={refresh}>Look again</Button>
			{/if}
		</div>
	</section>

	{#if setup.notes.length}
		<section class="space-y-4 border-t-2 border-ink pt-3">
			<h3 class="text-xl">Good to know about {nameOf('sources', source.kind)}</h3>
			{#each setup.notes as note, i (i)}
				<div class="space-y-2">
					<Markdown text={note.say} />
					{#if note.code}<CodeBlock code={note.code.text} label={note.code.label} title wrap />{/if}
				</div>
			{/each}
		</section>
	{/if}

	<Button look="primary" onclick={onclose}>{heard ? 'Done' : 'Close'}</Button>
</div>
