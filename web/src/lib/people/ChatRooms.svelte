<!-- Finds the chats that a bot can post in, so nobody has to look for an ID. -->
<script lang="ts">
	import { api, call, explain } from '#lib/api/index.ts';
	import { Button, Select } from '#lib/ui/index.ts';

	interface Props {
		kind: string;
		/** The settings of the bot, once there are enough. */
		config: Record<string, string> | undefined;
		/** The ID of the chosen chat. It can also be typed, or come from linking an account. */
		value: string;
		/** The person's own chat with the bot, once they linked their account. */
		own?: string | undefined;
	}
	let { kind, config, value = $bindable(), own }: Props = $props();
	let rooms = $state<readonly { id: string; name: string }[]>([]);
	let add = $state('');
	let status = $state('');
	let busy = $state(false);
	let current = 0;
	const bot = $derived(config && JSON.stringify(config));
	$effect(() => {
		void bot;
		return () => {
			current++;
			rooms = [];
			add = '';
			status = '';
			busy = false;
		};
	});

	async function find() {
		const request = ++current;
		busy = true;
		status = 'Looking…';
		try {
			const found = await call(api.POST('/api/v1/channels/rooms', { body: { kind, config: config ?? {} } }));
			if (request !== current) return;
			rooms = found.rooms ?? [];
			add = found.add ?? '';
			status = rooms.length ? '' : 'The bot isn’t in any chat yet. Add it to one, then look again.';
		} catch (error) {
			if (request === current) status = explain(error);
		} finally {
			if (request === current) busy = false;
		}
	}
	const options = $derived([
		{ value: '', label: 'Choose a chat' },
		...(own ? [{ value: own, label: 'Your private chat' }] : []),
		...(value && value !== own && !rooms.some((room) => room.id === value) ? [{ value, label: value }] : []),
		...rooms.map((room) => ({ value: room.id, label: room.name || room.id }))
	]);
</script>

<div class="space-y-2">
	{#if rooms.length}<Select label="Chats of the bot" bind:value {options} />{/if}
	<div class="flex flex-wrap items-center gap-3 text-sm">
		<Button size="small" disabled={busy || !bot} onclick={find}>{rooms.length || add ? 'Look again' : 'Find a chat'}</Button>
		{#if add}<a class="underline" href={add} target="_blank" rel="noreferrer">
				Add the bot to {rooms.length ? 'another' : 'a'} chat
			</a>{/if}
	</div>
	<p role="status" class="text-sm text-ink-2 empty:hidden">{status}</p>
</div>
