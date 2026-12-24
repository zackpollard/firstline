<!-- Links someone to a group that is a channel of theirs already, so that what they press and write there counts. -->
<script lang="ts">
	import { api, call, type Channel } from '#lib/api/index.ts';
	import { Dialog, toast } from '#lib/ui/index.ts';
	import { channelBody } from './channels.ts';
	import ChatLink from './ChatLink.svelte';

	interface Props {
		/** The group. The dialog is open while there is one. */
		channel: Channel | undefined;
		onlinked: () => Promise<unknown>;
	}
	let { channel = $bindable(), onlinked }: Props = $props();

	async function link(group: Channel, linkCode: string) {
		try {
			const body = { ...channelBody(group), linkCode };
			await call(api.PUT('/api/v1/channels/{id}', { params: { path: { id: group.id } }, body }));
			toast.ok(`You are linked to ${group.name}. Its buttons work for you now.`);
			await onlinked();
		} catch (error) {
			toast.error(error);
		} finally {
			channel = undefined;
		}
	}
</script>

<Dialog bind:open={() => !!channel, (open) => void (open || (channel = undefined))} title="Link my account">
	{#if channel}
		{const group = $derived(channel)}
		<ChatLink
			kind={group.kind}
			channelId={group.id}
			help="Show which account is yours, in a private chat with the bot. Then what you press and write in {group.name} counts as yours."
			onlink={(_, code) => void link(group, code)}
		/>
	{/if}
</Dialog>
