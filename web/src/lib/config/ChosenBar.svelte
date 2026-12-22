<!-- How many rows of a list are chosen, and what can be done with them. It stays in sight while the list scrolls. -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { needs } from '#lib/needs/needs.svelte.ts';

	interface Props {
		/** Names it: "Selected checks". */
		label: string;
		/** "3 checks selected" */
		text: string;
		/** The buttons. */
		children: Snippet;
	}
	let { label, text, children }: Props = $props();
</script>

<div
	class={[
		'sticky z-20 mb-6 flex items-center gap-x-2 rounded-md bg-surface py-2 pr-2 pl-4 shadow-over max-md:top-2',
		needs.count ? 'md:top-[4.75rem]' : 'md:top-2'
	]}
	role="region"
	aria-label={label}
>
	<p class="mr-auto font-semibold" role="status">{text}</p>
	{@render children()}
</div>
