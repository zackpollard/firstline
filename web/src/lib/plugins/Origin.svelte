<!-- Who says they made a plugin, and which file it is. Firstline can't check a name, only the bytes. -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { visible, webLink } from '#lib/format.ts';
	import { CopyButton, Facts } from '#lib/ui/index.ts';
	import type { Fact } from '#lib/ui/Facts.svelte';
	import { inGroups, type Looked } from './plugins.ts';

	let { of, more = [] }: { of: Looked; more?: readonly (Fact | false | undefined)[] } = $props();
	const link = $derived(webLink(of.home));
	const by: Snippet = maker;
</script>

{#snippet maker()}
	{#if of.by}<span class="wrap-anywhere">{visible(of.by)}</span>{/if}
	{#if link}
		<a href={link} target="_blank" rel="noopener noreferrer" class="link block break-all">{visible(of.home)}</a>
	{/if}
{/snippet}
{#snippet digest()}
	<span class="figures font-mono text-sm break-words">{inGroups(of.sha256)}</span>
	<CopyButton text={of.sha256} label="Copy the SHA-256" class="align-middle" />
{/snippet}
{#snippet replaced()}
	{const was = $derived(of.replaces!)}
	<span class="wrap-anywhere">
		{of.installed} of {visible(was.name)}{#if was.by}, by {visible(was.by)}{/if}{#if was.origin}, from {visible(was.origin)}{/if}
	</span>
	{#if webLink(was.home)}<span class="block break-all">{visible(was.home)}</span>{/if}
{/snippet}
{#snippet origin()}<span class="wrap-anywhere">{visible(of.origin)}</span>{/snippet}

<Facts
	facts={[
		(!!of.by || !!link) && { label: 'Plugin by', value: by },
		!!of.origin && { label: 'File', value: origin },
		{ label: 'SHA-256', value: digest },
		!!of.replaces && { label: 'You have', value: replaced },
		...more
	]}
/>
