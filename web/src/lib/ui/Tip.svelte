<!-- A short explanation on hover, focus or tap. The content has to be something people can do without. -->
<script lang="ts">
	import { Tooltip } from 'bits-ui';
	import type { Snippet } from 'svelte';

	interface Props {
		text: string;
		children: Snippet;
		class?: string;
	}
	let { text, children, class: classes = '' }: Props = $props();
	let open = $state(false);
</script>

<Tooltip.Root bind:open delayDuration={250} disableCloseOnTriggerClick>
	<Tooltip.Trigger
		class={['inline-flex cursor-help items-center underline decoration-ink-3 decoration-dotted underline-offset-4', classes]}
		onclick={() => (open = true)}
	>
		{@render children()}
	</Tooltip.Trigger>
	<Tooltip.Portal>
		<Tooltip.Content
			sideOffset={6}
			collisionPadding={12}
			class="z-70 max-w-72 rounded-md bg-ink px-3 py-2 text-sm text-ground motion-safe:animate-[rise_.12s_var(--ease-out)]"
		>
			{text}
		</Tooltip.Content>
	</Tooltip.Portal>
</Tooltip.Root>
