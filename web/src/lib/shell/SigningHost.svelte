<!--
  Shows what somebody agrees to with their passkey while the browser asks for it, for whatever doesn't say that on
  its own page. The root layout has the only one, above the dialogs that send such requests and below the toasts.
-->
<script lang="ts">
	import { AlertDialog } from 'bits-ui';
	import { onDestroy } from 'svelte';
	import ActionText from '#lib/parts/ActionText.svelte';
	import NoPasskey from '#lib/parts/NoPasskey.svelte';
	import { signer } from '#lib/signing.svelte.ts';
	import { Button, Notice } from '#lib/ui/index.ts';

	// The text stays while the dialog closes.
	let shown = $state.raw(signer.current);
	$effect.pre(() => {
		if (signer.current) shown = signer.current;
	});
	onDestroy(() => signer.cancel());
</script>

<AlertDialog.Root
	bind:open={
		() => signer.current !== undefined,
		(open) => {
			if (!open) signer.cancel();
		}
	}
>
	<AlertDialog.Portal>
		<AlertDialog.Overlay class="fixed inset-0 z-58 bg-[var(--shade)] motion-safe:animate-[fade_.12s]" />
		<AlertDialog.Content
			class="fixed inset-x-0 bottom-0 z-58 max-h-[92dvh] overflow-y-auto bg-ground p-5 pb-[calc(1.25rem+env(safe-area-inset-bottom))] shadow-over outline-none max-md:rounded-t-md md:inset-auto md:top-1/2 md:left-1/2 md:w-[min(34rem,94vw)] md:-translate-1/2 md:rounded-md md:p-6"
		>
			{#if shown}
				<AlertDialog.Title level={2} class="sign text-2xl">Confirm with your passkey</AlertDialog.Title>
				<AlertDialog.Description class="mt-3 text-ink-2">
					{shown.problem ? 'You agree to exactly this:' : 'Your browser asks for it now. You agree to exactly this:'}
				</AlertDialog.Description>
				<div class="mt-3"><ActionText text={shown.action} /></div>
				{#if shown.problem}<Notice tone="bad" live class="mt-4">{shown.problem}</Notice>{/if}
				{#if shown.tried}<div class="mt-4"><NoPasskey signedIn /></div>{/if}
				<div class="mt-6 flex flex-col gap-2.5 md:flex-row-reverse">
					<Button look="primary" busy={!shown.problem} onclick={() => signer.again()}>
						{shown.problem ? 'Use your passkey' : 'Waiting for your passkey'}
					</Button>
					<AlertDialog.Cancel>
						{#snippet child({ props })}<Button {...props}>Cancel</Button>{/snippet}
					</AlertDialog.Cancel>
				</div>
			{/if}
		</AlertDialog.Content>
	</AlertDialog.Portal>
</AlertDialog.Root>
