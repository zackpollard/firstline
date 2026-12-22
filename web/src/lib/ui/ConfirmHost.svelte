<!--
  Shows what `confirm(...)` asks. The root layout has the only one, so a sheet can come after it in the page. Its layer
  is above theirs for that reason, and below the toasts.
-->
<script lang="ts">
	import { AlertDialog } from 'bits-ui';
	import { explain } from '#lib/api/index.ts';
	import Button from './Button.svelte';
	import { confirmation, type Confirmation } from './confirm.svelte.ts';
	import Notice from './Notice.svelte';

	let problem = $state<string>();
	// The text stays while the dialog closes.
	let shown = $state.raw<Confirmation>();
	$effect.pre(() => {
		if (!confirmation.current) return;
		shown = confirmation.current;
		problem = undefined;
	});

	// Once the work has begun it can't be called off, so the dialog stays until it's clear how it went.
	let running = $state(false);

	async function go() {
		const asked = confirmation.current;
		problem = undefined;
		running = true;
		try {
			await asked?.run?.();
			confirmation.settle(asked, true);
		} catch (error) {
			if (confirmation.current === asked) problem = explain(error);
		} finally {
			running = false;
		}
	}
</script>

<AlertDialog.Root
	bind:open={
		() => confirmation.current !== undefined,
		(open) => {
			if (!open && !running) confirmation.settle(confirmation.current, false);
		}
	}
>
	<AlertDialog.Portal>
		<AlertDialog.Overlay class="fixed inset-0 z-55 bg-[var(--shade)] motion-safe:animate-[fade_.12s]" />
		<AlertDialog.Content
			class="fixed inset-x-0 bottom-0 z-55 max-h-[92dvh] overflow-y-auto bg-ground p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] shadow-over outline-none max-md:rounded-t-md md:inset-auto md:top-1/2 md:left-1/2 md:w-[min(30rem,94vw)] md:-translate-1/2 md:rounded-md md:p-6"
		>
			{#if shown}
				<AlertDialog.Title level={2} class="sign text-2xl">{shown.title}</AlertDialog.Title>
				<AlertDialog.Description class="mt-3 text-ink-2">
					{shown.body}
					{#if shown.effects}
						<ul class="mt-2 list-disc space-y-1 pl-5">
							{#each shown.effects as effect (effect)}<li>{effect}</li>{/each}
						</ul>
					{/if}
				</AlertDialog.Description>
				{#if problem}<Notice tone="bad" live class="mt-4">{problem}</Notice>{/if}
				<div class="mt-6 flex flex-col gap-2.5 md:flex-row-reverse">
					<Button look={shown.danger ? 'danger' : 'primary'} onclick={go}>{shown.action}</Button>
					<AlertDialog.Cancel>
						{#snippet child({ props })}<Button {...props} disabled={running}>Cancel</Button>{/snippet}
					</AlertDialog.Cancel>
				</div>
			{/if}
		</AlertDialog.Content>
	</AlertDialog.Portal>
</AlertDialog.Root>
