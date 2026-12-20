<!-- For objects from config files, which the server won't let anyone edit here. -->
<script lang="ts">
	import FileCode from '@lucide/svelte/icons/file-code';

	interface Props {
		/** A small mark for a row, or a full explanation for a form. */
		look?: 'mark' | 'notice';
	}
	let { look = 'mark' }: Props = $props();
	const why = 'This comes from your config files. Change it there.';
</script>

{#if look === 'mark'}
	<span title={why} class="inline-flex items-center gap-1 text-sm whitespace-nowrap text-ink-2">
		<FileCode class="size-3.5" />From files
	</span>
{:else}
	<p class="flex gap-2.5 bg-sunken px-3.5 py-3"><FileCode class="mt-1 size-4 shrink-0" />{why}</p>
{/if}
