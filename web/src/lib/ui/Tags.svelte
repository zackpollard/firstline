<script lang="ts">
	import X from '@lucide/svelte/icons/x';

	interface Props {
		items: { value: string; label: string }[];
		mono?: boolean;
		onremove: (value: string) => void;
	}
	let { items, mono = false, onremove }: Props = $props();
</script>

{#if items.length}
	<ul class="mt-2 flex flex-wrap gap-1.5">
		{#each items as item (item.value)}
			<li class="flex max-w-full items-center rounded-sm bg-sunken pl-2.5">
				<span class={['truncate py-1', mono && 'font-mono text-sm']}>{item.label}</span>
				<button
					type="button"
					aria-label="Remove {item.label}"
					class="p-1.5 text-ink-2 hover:text-ink pointer-coarse:p-3"
					onclick={() => onremove(item.value)}
				>
					<X class="size-3.5" />
				</button>
			</li>
		{/each}
	</ul>
{/if}
