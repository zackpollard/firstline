<!--
  A dialog for one short task. On phones it comes up from the bottom. The content is only created
  while it's open, so a form inside starts fresh every time.

      <Dialog bind:open title="Add a rota">
        <Form of={rota} submit="Add rota" ondone={() => (open = false)} oncancel={() => (open = false)}>…</Form>
      </Dialog>
-->
<script lang="ts">
	import X from '@lucide/svelte/icons/x';
	import { Dialog } from 'bits-ui';
	import type { Snippet } from 'svelte';

	interface Props {
		open: boolean;
		title: string;
		description?: string;
		size?: 'normal' | 'wide';
		/** `side` is a sheet on the right, for details beside the page. On phones both look the same. */
		place?: 'middle' | 'side';
		onclose?: () => void;
		children: Snippet;
	}
	let { open = $bindable(), title, description, size = 'normal', place = 'middle', onclose, children }: Props = $props();

	let content = $state<HTMLElement | null>(null);

	const places = {
		middle:
			'md:inset-auto md:top-1/2 md:left-1/2 md:max-h-[85dvh] md:-translate-1/2 md:rounded-md motion-safe:md:animate-[rise_.16s_var(--ease-out)]',
		side: 'md:inset-y-0 md:right-0 md:left-auto md:max-h-none motion-safe:md:animate-[sheet-side_.2s_var(--ease-out)]'
	};
</script>

<Dialog.Root
	bind:open
	onOpenChange={(nowOpen) => {
		if (!nowOpen) onclose?.();
	}}
>
	<Dialog.Portal>
		<Dialog.Overlay class="fixed inset-0 z-40 bg-[var(--shade)] motion-safe:animate-[fade_.15s]" />
		<Dialog.Content
			bind:ref={content}
			onOpenAutoFocus={(event) => {
				// The browser's own autofocus only works on a page that loads. Without such a field it's the first button.
				const field = content?.querySelector<HTMLElement>('[autofocus]');
				if (!field) return;
				event.preventDefault();
				field.focus({ preventScroll: true });
			}}
			class={[
				'fixed inset-x-0 bottom-0 z-50 flex max-h-[92dvh] flex-col bg-ground shadow-over outline-none max-md:rounded-t-md motion-safe:animate-[sheet-up_.22s_var(--ease-out)]',
				size === 'wide' ? 'md:w-[min(56rem,94vw)]' : 'md:w-[min(34rem,94vw)]',
				places[place]
			]}
		>
			<div class="flex items-start justify-between gap-4 border-b-2 border-ink px-5 pt-5 pb-3 md:px-6">
				<div class="min-w-0">
					<Dialog.Title level={2} class="sign text-2xl">{title}</Dialog.Title>
					{#if description}<Dialog.Description class="mt-1.5 text-ink-2">{description}</Dialog.Description>{/if}
				</div>
				<Dialog.Close
					class="-mt-1 -mr-2 grid size-9.5 shrink-0 place-items-center rounded-md hover:bg-hover pointer-coarse:size-11"
					aria-label="Close"
				>
					<X class="size-5" />
				</Dialog.Close>
			</div>
			<div
				class="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 py-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] md:px-6"
			>
				{@render children()}
			</div>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>
