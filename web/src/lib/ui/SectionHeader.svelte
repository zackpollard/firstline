<!--
  The heading of a section that has several pages, for its layout. Each page inside sets the browser
  tab's title itself with `PageTitle`. A page on its own uses `PageHeader`.
-->
<script lang="ts" module>
	import type { Snippet } from 'svelte';

	export interface HeaderProps {
		title: string;
		/** One sentence. Leave it out where the title says it all. */
		lede?: string;
		/** Where this page belongs: the list it came from. */
		back?: { href: string; label: string };
		actions?: Snippet;
		/** Closer together above tabs, and without the sentence on phones, where it would push every tab's content down. */
		tabbed?: boolean;
		/** Status and facts under the title. */
		children?: Snippet;
	}
</script>

<script lang="ts">
	import BackLink from './BackLink.svelte';

	let { title, lede, back, actions, tabbed = false, children }: HeaderProps = $props();
</script>

<header class={tabbed ? 'mb-4' : 'mb-7'}>
	{#if back}
		<BackLink {...back} />
	{/if}
	<div class="flex flex-wrap items-start justify-between gap-x-8 gap-y-4">
		<div class="min-w-0">
			<h1 tabindex="-1" class="text-3xl">{title}</h1>
			{#if lede}<p class={['mt-2 max-w-prose text-ink-2', tabbed && 'max-md:hidden']}>{lede}</p>{/if}
		</div>
		{#if actions}<div class="flex flex-wrap items-center gap-2">{@render actions()}</div>{/if}
	</div>
	{#if children}<div class="mt-3">{@render children()}</div>{/if}
</header>
