<!-- Tells people who can't change the settings on a page why its forms are off. -->
<script lang="ts">
	import { session } from '#lib/session.svelte.ts';
	import { Notice } from '#lib/ui/index.ts';

	let { class: classes = 'mb-8' }: { class?: string } = $props();
</script>

{#if !session.can('admin')}<Notice tone="idle" class={classes}>
		You can look at these settings. Only an admin can change them.
	</Notice>{/if}
