<!-- What people outside can see of this, and how to change it. -->
<script lang="ts">
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import Globe from '@lucide/svelte/icons/globe';
	import Lock from '@lucide/svelte/icons/lock';
	import { shared } from '#lib/data/index.ts';
	import { compareTimes } from '#lib/format.ts';
	import { publicTitle } from '#lib/room/public.ts';
	import { Button, Section, Time } from '#lib/ui/index.ts';
	import PublicTitleDialog from './PublicTitleDialog.svelte';
	import PublicUpdate from './PublicUpdate.svelte';
	import { useRoom } from './room.svelte.ts';

	const room = useRoom();
	const incident = $derived(room.incident);
	const title = $derived(publicTitle(incident, shared.components.data ?? []));
	const last = $derived(room.detail.updates.toSorted((a, b) => compareTimes(b.createdAt, a.createdAt))[0]);
	let doing = $state<'title' | 'update'>();
</script>

<Section title="What outsiders see">
	{#if incident.public}
		<p class="flex items-start gap-2">
			<Globe class="mt-1 size-4 shrink-0" />
			<span>On the status page as <strong class="font-semibold">{title}</strong>.</span>
		</p>
		<p class="mt-1 pl-6 text-ink-2">
			{#if last}The last update was <Time at={last.createdAt} />.{:else}There are no updates yet.{/if}
		</p>
	{:else}
		<p class="flex items-start gap-2">
			<Lock class="mt-1 size-4 shrink-0" />
			<span>
				Nothing. This incident is internal{incident.publicLocked
					? ', because someone made it so'
					: ', because nothing it affects is on the status page'}.
			</span>
		</p>
	{/if}
	<div class="mt-3 flex flex-wrap gap-2">
		{#if incident.public}
			<Button size="small" needs="responder" onclick={() => void (doing = 'update')}>Post an update</Button>
			<Button size="small" needs="responder" onclick={() => void (doing = 'title')}>Change the title</Button>
			<Button size="small" needs="responder" onclick={() => room.hide()}>Make it internal</Button>
			{#if room.publicUrl}<Button size="small" look="quiet" icon={ExternalLink} href={room.publicUrl} target="_blank">
					Open the page
				</Button>{/if}
		{:else}
			<Button size="small" needs="responder" onclick={() => void (doing = 'update')}>Make it public</Button>
		{/if}
	</div>
</Section>

{#if doing === 'title'}<PublicTitleDialog onclose={() => (doing = undefined)} />
{:else if doing === 'update'}<PublicUpdate onclose={() => (doing = undefined)} />{/if}
