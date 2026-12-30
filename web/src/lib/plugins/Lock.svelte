<!-- Whether plugins' code runs on every server. Where its process can't be locked, that's an admin's decision. -->
<script lang="ts">
	import { api, call, type PluginLock } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { Button, confirm, Notice, Time, toast, Who } from '#lib/ui/index.ts';

	const lock = resource((signal) => call(api.GET('/api/v1/plugin-lock', { signal })), { on: ['settings.changed'] });
	const guide = 'https://github.com/zackpollard/firstline/blob/main/docs/security.md#the-code-of-plugins';

	/** Which servers, for the end of a sentence. */
	const where = ({ replicas, without }: PluginLock) =>
		replicas <= 1
			? 'on this server'
			: without === replicas
				? 'on any of your servers'
				: `on ${without} of your ${replicas} servers`;

	async function save(allowed: boolean) {
		lock.set(await call(api.PUT('/api/v1/plugin-lock', { body: { allowed } })));
		toast.ok(allowed ? "Plugins' code runs without the lock now." : "Plugins' code only runs with the lock again.");
	}
	const allow = () =>
		confirm({
			title: "Run plugins' code without the lock?",
			body: 'The lock is there for the day that somebody finds a way out of the language that the code is written in. Without it, such code could read what Firstline can read: its database, its key and every login in it.',
			effects: ['This counts for every plugin with code, also for ones that somebody adds later.'],
			action: 'Run it without the lock',
			danger: true,
			run: () => save(true)
		});
</script>

{#if lock.error}
	<Notice tone="warn" title="Firstline couldn't find out whether the code of plugins runs here">
		{lock.error.message}
		{#snippet actions()}<Button onclick={() => lock.refresh()}>Try again</Button>{/snippet}
	</Notice>
{:else if lock.data && (lock.data.without || lock.data.allowed)}
	{const it = $derived(lock.data)}
	{#if it.allowed}
		<Notice tone="warn" title="Plugins' code runs without the lock">
			{#if it.at}<Who actor={it.by} /> allowed that <Time at={it.at} />.{/if}
			{it.without
				? `Firstline can't lock its process ${where(it)}.`
				: 'Every server can lock its process now, so nothing needs this any more.'}
			{#snippet actions()}<Button onclick={() => save(false)}>Only run it with the lock</Button>{/snippet}
		</Notice>
	{:else}
		<Notice tone="warn" title="The code of plugins doesn't run {where(it)}">
			Firstline locks its process, so that it can't reach files, the network or other programs. That needs Linux and a container
			that allows it. Plugins without code don't need it.
			<a class="link" href={guide} target="_blank" rel="noopener noreferrer">What the lock is, and what usually helps</a>
			{#snippet actions()}<Button onclick={allow}>Run it without the lock</Button>{/snippet}
		</Notice>
	{/if}
{/if}
