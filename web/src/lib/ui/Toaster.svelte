<script lang="ts">
	import X from '@lucide/svelte/icons/x';
	import Glyph from './Glyph.svelte';
	import { toast } from './toast.svelte.ts';
</script>

<!-- The live regions exist from the start, because screen readers only announce changes to ones they know. -->
<div
	class="pointer-events-none fixed inset-x-3 top-[calc(0.75rem+env(safe-area-inset-top))] z-60 flex flex-col gap-2 md:top-auto md:right-6 md:bottom-6 md:left-auto md:w-96"
>
	{#each [{ tone: 'ok', role: 'status' }, { tone: 'bad', role: 'alert' }] as const as region (region.tone)}
		<div role={region.role} class="contents">
			{#each toast.list.filter((t) => t.tone === region.tone) as t (t.id)}
				<div
					class="pointer-events-auto flex items-start gap-2.5 rounded-md bg-ink py-2.5 pr-1.5 pl-3 text-ground shadow-over motion-safe:animate-[rise_.18s_var(--ease-out)]"
				>
					<Glyph shape={t.tone === 'ok' ? 'ok' : 'stop'} class="mt-1" />
					<p class="min-w-0 flex-1 py-0.5 text-sm"><span class="sr-only">{t.tone === 'bad' ? 'Problem: ' : ''}</span>{t.text}</p>
					{#if t.action}
						{const action = $derived(t.action)}
						<button
							type="button"
							class="rounded-sm px-2 py-0.5 text-sm font-semibold underline underline-offset-2"
							onclick={() => {
								action.run();
								toast.close(t.id);
							}}
						>
							{action.label}
						</button>
					{/if}
					<button
						type="button"
						class="rounded-sm p-1.5 opacity-70 hover:opacity-100"
						aria-label="Close"
						onclick={() => toast.close(t.id)}
					>
						<X class="size-4" />
					</button>
				</div>
			{/each}
		</div>
	{/each}
</div>
