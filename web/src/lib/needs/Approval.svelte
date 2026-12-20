<!--
  One action that waits for a yes or a no. What would run comes from the stored call and nowhere else;
  the responder's own words are kept apart and marked as its claim. Used by the "needs you" sheet and
  the incident room.
-->
<script lang="ts">
	import { tick } from 'svelte';
	import { api, call as request, type ToolCall } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { exactValue, visible } from '#lib/format.ts';
	import { Button, Checkbox, Field, Status, Textarea, Time, toast } from '#lib/ui/index.ts';
	import { exactGrant } from './collect.ts';

	interface Props {
		call: ToolCall;
		ondecided?: () => void;
		/** Offers to approve similar calls too, and opens whatever lets someone say which. Replaces the checkbox. */
		onsimilar?: () => void;
	}
	let { call, ondecided, onsimilar }: Props = $props();

	const args = $derived(typeof call.args === 'object' && call.args !== null ? Object.entries(call.args) : []);
	const runner = $derived(shared.runners.data?.find((r) => r.id === call.runnerId));

	// Escaped like a value, but without the quotes, which would only be noise here.
	const exactName = (name: string) => exactValue(name).slice(1, -1);

	let again = $state(false);
	let rejecting = $state(false);
	let comment = $state('');

	let article = $state<HTMLElement>();
	/** The button that was pressed to go back is gone, so the focus goes to the one that started it. */
	async function back() {
		rejecting = false;
		await tick();
		article?.querySelector<HTMLElement>('[data-reject]')?.focus();
	}

	async function decide(approve: boolean) {
		await request(
			api.POST('/api/v1/toolcalls/{id}/decide', {
				params: { path: { id: call.id } },
				body: { approve, ...(comment && { comment }), ...(approve && again && { grant: exactGrant(call.args) }) }
			})
		);
		toast.ok(approve ? `Approved. ${call.tool} runs now.` : 'Rejected. The responder has been told.');
		ondecided?.();
		await shared.waiting.refresh();
	}
</script>

<article bind:this={article} aria-label="Approve {call.tool}">
	<p class="text-ink-2">
		{call.actor.kind === 'agent' ? 'The responder wants to run' : 'A connected agent wants to run'}
	</p>
	<div class="mt-2 rounded-md bg-sunken p-3.5">
		<p class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
			<span class="font-mono text-lg font-semibold break-all">{visible(call.tool)}</span>
			<Status group="toolClass" value={call.class} />
		</p>
		<dl class="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 border-t border-line pt-2">
			{#if call.runnerId}
				<dt class="text-ink-2">on</dt>
				<dd class="font-semibold">
					{#if runner}{visible(runner.name)}{:else}<span class="font-mono text-sm">{call.runnerId}</span>{/if}
				</dd>
			{/if}
			{#each args as [name, value] (name)}
				<dt class="font-mono text-sm leading-[1.7] text-ink-2"><span class="whitespace-pre-wrap">{exactName(name)}</span></dt>
				<dd class="font-mono text-sm leading-[1.7] break-all"><span class="whitespace-pre-wrap">{exactValue(value)}</span></dd>
			{/each}
		</dl>
	</div>
	{#if call.reason}
		<div class="mt-3 border-l-3 border-line-strong pl-3">
			<p class="text-sm text-ink-2">Its reason, in its own words</p>
			<p class="whitespace-pre-line">{visible(call.reason)}</p>
		</div>
	{/if}
	<p class="mt-3 text-sm text-ink-2">
		{call.decisionWhy ? visible(call.decisionWhy) : 'Policy asks for a person here.'}
		{#if call.expiresAt}The request expires <Time at={call.expiresAt} />.{/if}
	</p>

	{#if rejecting}
		<Field label="Tell the responder why" optional class="mt-4"><Textarea bind:value={comment} rows={2} autofocus /></Field>
		<div class="mt-3 flex flex-wrap gap-2.5">
			<Button look="danger" needs="responder" onclick={() => decide(false)}>Reject it</Button>
			<Button look="quiet" onclick={() => void back()}>Back</Button>
		</div>
	{:else}
		<div class="mt-4 flex flex-wrap gap-2.5">
			<Button look="call" needs="responder" class="min-w-32" onclick={() => decide(true)}>Approve</Button>
			{#if onsimilar}<Button needs="responder" onclick={onsimilar}>Approve similar</Button>{/if}
			<Button needs="responder" data-reject class="min-w-24" onclick={() => void (rejecting = true)}>Reject</Button>
		</div>
		{#if !onsimilar}
			<Checkbox bind:checked={again} label="Don't ask again for exactly this during this incident" class="mt-3.5" />
		{/if}
	{/if}
</article>
