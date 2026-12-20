<!-- A person's initials and name. -->
<script lang="ts">
	import { names } from '#lib/data/index.ts';

	interface Props {
		id: string;
		/** Only the initials, with the name as the tooltip. */
		compact?: boolean;
	}
	let { id, compact = false }: Props = $props();
	const name = $derived(names.user(id));
	const initials = $derived(
		name
			.split(/\s+/)
			.map((part) => part[0] ?? '')
			.slice(0, 2)
			.join('')
			.toUpperCase()
	);
</script>

<span class="inline-flex items-center gap-2 align-middle">
	<span
		class="sign grid size-[1.6em] shrink-0 place-items-center rounded-full bg-ink-2 text-[0.8em] text-ground"
		title={compact ? name : undefined}
		aria-hidden={!compact}
		role={compact ? 'img' : undefined}
		aria-label={compact ? name : undefined}
	>
		{initials}
	</span>
	{#if !compact}<span class="min-w-0">{name}</span>{/if}
</span>
