<!--
  Switches between views of the same thing inside a page. For sections with their own address, use
  `LinkTabs`, so people can link to one and go back.
-->
<script lang="ts" generics="V extends string">
	import { Tabs } from 'bits-ui';
	import type { Snippet } from 'svelte';
	import { moreBeside } from './more-beside.ts';
	import { tabStyle } from './tabs.ts';

	interface Props {
		value: V;
		/** Names the set for screen readers. */
		label: string;
		tabs: readonly { value: V; label: string; count?: number | undefined }[];
		/** The content of the open tab. */
		children: Snippet<[V]>;
	}
	let { value = $bindable(), label, tabs, children }: Props = $props();
</script>

<Tabs.Root bind:value={() => value, (next) => (value = next as V)}>
	<Tabs.List
		{@attach moreBeside}
		aria-label={label}
		class="fade-more flex gap-6 overflow-x-auto border-b border-line [scrollbar-width:none] max-sm:gap-4"
	>
		{#each tabs as tab (tab.value)}
			<Tabs.Trigger value={tab.value} class={tabStyle}>
				{tab.label}
				{#if tab.count !== undefined}<span class="figures font-normal text-ink-2">{tab.count}</span>{/if}
			</Tabs.Trigger>
		{/each}
	</Tabs.List>
	{#each tabs as tab (tab.value)}
		<Tabs.Content value={tab.value} class="pt-5">
			{#if value === tab.value}{@render children(tab.value)}{/if}
		</Tabs.Content>
	{/each}
</Tabs.Root>
