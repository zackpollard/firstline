<!-- What makes a channel loud enough for the night, and two ways to find out whether it is. -->
<script lang="ts">
	import Moon from '@lucide/svelte/icons/moon';
	import { tick } from 'svelte';
	import { api, call, type Channel } from '#lib/api/index.ts';
	import Steps from '#lib/config/Steps.svelte';
	import { Button, Dialog, Markdown, Time, toast } from '#lib/ui/index.ts';
	import { channelNight, deviceNight } from './night.ts';

	interface Props {
		open: boolean;
		channel: Channel;
		/** It's the browser someone is holding. */
		here: boolean;
		/** Sends a test through the channel, and says how it went. */
		test: (channel: Channel) => Promise<void>;
		onchanged: () => Promise<unknown>;
	}
	let { open = $bindable(), channel, here, test, onchanged }: Props = $props();

	const night = $derived(
		here ? deviceNight(navigator.userAgent, matchMedia('(display-mode: standalone)').matches) : channelNight(channel)
	);
	const then = $derived(night.steps.length ? 'These settings say that a page does.' : 'Find out what yours does with a page.');
	const params = $derived({ path: { id: channel.id } });

	let outcome = $state<HTMLElement>();
	async function changed() {
		await onchanged();
		await tick();
		outcome?.focus();
	}
	async function plan() {
		await call(api.POST('/api/v1/channels/{id}/night-test', { params }));
		toast.ok('The night test comes in 2 hours.');
		await changed();
	}
	async function callOff() {
		await call(api.DELETE('/api/v1/channels/{id}/night-test', { params }));
		toast.ok("There's no night test any more.");
		await changed();
	}
</script>

<Dialog bind:open title="Will {channel.name} wake you?" description="Phones hold back what doesn't matter at night. {then}">
	<div class="space-y-6">
		{#if night.steps.length}<Steps steps={night.steps} choice={!here} />{/if}
		<section class="space-y-3 border-t border-line pt-5">
			<h3 class="font-semibold">Try it</h3>
			<Markdown text={night.test.say} />
			<Button onclick={() => test(channel)}>Send a test</Button>
			<!-- Takes the focus from the button that was pressed, which makes way for another. -->
			<p bind:this={outcome} tabindex="-1" class={['pt-2 outline-none', !channel.nightTestAt && 'text-ink-2']}>
				{#if channel.nightTestAt}
					<strong class="font-semibold">The night test comes at <Time at={channel.nightTestAt} as="clock" />.</strong>
					Put the phone where it lies at night and leave it alone until then. The test says when it was sent.
				{:else}
					A phone that has been lying still for a while sleeps deeper, and holds back more. This finds out what a page does then.
				{/if}
			</p>
			{#if channel.nightTestAt}<Button onclick={callOff}>Call it off</Button>
			{:else}<Button icon={Moon} onclick={plan}>Page me in 2 hours</Button>{/if}
		</section>
		{#each night.notes as note, i (i)}<div class="text-ink-2"><Markdown text={note.say} /></div>{/each}
	</div>
</Dialog>
