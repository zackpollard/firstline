<!-- What people do most. The rest is in the details, next to what it changes. -->
<script lang="ts">
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import FlaskConical from '@lucide/svelte/icons/flask-conical';
	import Link from '@lucide/svelte/icons/link';
	import Merge from '@lucide/svelte/icons/merge';
	import Pencil from '@lucide/svelte/icons/pencil';
	import { shared } from '#lib/data/index.ts';
	import { compareTimes } from '#lib/format.ts';
	import { Button, Menu, toast } from '#lib/ui/index.ts';
	import EditDialog from './EditDialog.svelte';
	import MergeDialog from './MergeDialog.svelte';
	import PageSomeone from './PageSomeone.svelte';
	import Postmortem from './Postmortem.svelte';
	import ReopenDialog from './ReopenDialog.svelte';
	import { useRoom } from './room.svelte.ts';
	import RunTool from './RunTool.svelte';
	import StatusDialog from './StatusDialog.svelte';

	const room = useRoom();
	const others = $derived(
		(shared.overview.data?.incidents ?? [])
			.filter((i) => i.id !== room.id)
			.toSorted((a, b) => compareTimes(a.activeSince, b.activeSince) || a.number - b.number)
	);
	let doing = $state<'merge' | 'page' | 'tool' | 'resolve' | 'reopen' | 'edit' | 'postmortem'>();
	const close = () => (doing = undefined);

	async function copyLink() {
		await navigator.clipboard.writeText(location.href.split('#')[0]!);
		toast.ok('The link is copied.');
	}
</script>

<div class="mt-6 flex flex-wrap items-center gap-2">
	{#if room.resolved}
		<Button needs="responder" onclick={() => void (doing = 'reopen')}>Reopen</Button>
		<Button needs="responder" onclick={() => void (doing = 'postmortem')}>
			{room.incident.postmortem ? 'Edit the postmortem' : 'Write the postmortem'}
		</Button>
	{:else}
		{#if room.mine}
			<Button needs="responder" onclick={() => room.setOwner('agent')}>Give it back</Button>
		{:else}
			<Button needs="responder" onclick={() => room.take()}>Take it</Button>
		{/if}
		<Button needs="responder" onclick={() => void (doing = 'resolve')}>Resolve</Button>
		<Button needs="responder" onclick={() => void (doing = 'page')}>Page someone</Button>
		<Button needs="responder" onclick={() => void (doing = 'tool')}>Run a tool</Button>
	{/if}
	<Menu
		label="More for #{room.incident.number}"
		items={[
			{ label: 'Change the title or summary', icon: Pencil, needs: 'responder', run: () => void (doing = 'edit') },
			...(!room.resolved && others.length
				? [{ label: 'Merge into…', icon: Merge, needs: 'responder' as const, run: () => void (doing = 'merge') }]
				: []),
			...(room.publicUrl ? [{ label: 'See it on the status page', icon: ExternalLink, href: room.publicUrl }] : []),
			{
				label: room.room.practice ? "It wasn't a practice run" : 'It was a practice run',
				icon: FlaskConical,
				needs: 'responder',
				run: () => room.setPractice(!room.room.practice)
			},
			{ label: 'Copy the link to this room', icon: Link, run: copyLink }
		]}
	/>
</div>

{#if doing === 'merge'}<MergeDialog {others} onclose={close} />
{:else if doing === 'page'}<PageSomeone onclose={close} />
{:else if doing === 'tool'}<RunTool onclose={close} />
{:else if doing === 'resolve'}<StatusDialog to="resolved" onclose={close} />
{:else if doing === 'reopen'}<ReopenDialog onclose={close} />
{:else if doing === 'edit'}<EditDialog onclose={close} />
{:else if doing === 'postmortem'}<Postmortem onclose={close} />{/if}
