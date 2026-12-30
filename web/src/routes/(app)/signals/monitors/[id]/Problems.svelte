<!-- What an app report's app says is wrong with itself, and what to do about it. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call, type AppProblem, type Check, type Monitor } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { visible, webLink } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Empty, Loadable, Markdown, Section, Status, Time } from '#lib/ui/index.ts';

	/** The key of the row that says how many more there are (domain.MoreKey); a problem's own key is 16 hex characters. */
	const MORE = 'more';

	let {
		monitor,
		checks,
		problems,
		onchange
	}: {
		monitor: Monitor;
		checks: readonly Check[] | undefined;
		problems: Resource<AppProblem[]>;
		onchange: () => Promise<unknown>;
	} = $props();

	const current = $derived((problems.data ?? []).filter((p) => p.overSince === null));
	const over = $derived((problems.data ?? []).filter((p) => p.overSince !== null));
	const checkOf = (p: AppProblem) => checks?.find((c) => c.id === p.checkId);
	const admin = $derived(session.can('admin'));
	/** What's listed is what the last readable answer said, not what the app says now: the last ask
	 *  failed, or nobody watches the monitor at all. */
	const stale = $derived(!monitor.enabled || !!monitor.lastError);
	const help = $derived(monitor.config.help?.trim() ? monitor.config.help : '');

	/** Whether it's waiting to be seen again. Without a check, it could also be waiting for room. */
	const seenOnce = (p: AppProblem) => (p.checkId ? checkOf(p)?.state === 'ok' : p.firstSeenAt === p.lastSeenAt && soon);
	/** Under an hour between looks, a problem has to be in two answers in a row. */
	const soon = $derived(monitor.intervalSeconds < 3600);

	const checkPage = (name: string) =>
		`${resolve('signals/checks')}?${new URLSearchParams({ source: 'src_builtin', search: name })}`;

	async function mute(p: AppProblem, muted: boolean) {
		await call(api.PATCH('/api/v1/checks', { body: { ids: [p.checkId!], edit: { muted } } }));
		await Promise.all([problems.refresh(), onchange()]);
	}
</script>

<Section title="Problems">
	<Loadable from={problems} rows={3}>
		{#snippet children()}
			{#if help && current.length}
				<div class="mb-4">
					<h3 class="mb-1 font-semibold">What to do about it</h3>
					<Markdown text={help} />
				</div>
			{/if}
			{#if current.length}
				{#if stale}
					<p class="mb-2 text-sm text-ink-2">It said this when it last answered:</p>
				{/if}
				<ul aria-label="Problems of {monitor.name}">
					{#each current as p (p.key)}
						{const check = $derived(checkOf(p))}
						{const more = $derived(p.key === MORE)}
						<li class="border-t border-line py-3 first:border-t-0">
							<p class="wrap-anywhere">{visible(p.text)}</p>
							<p class="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-ink-2">
								{#if check && !more}
									{#if check.muted}
										<span>Muted</span>
									{:else if check.state !== 'ok'}
										<Status group="checkState" value={check.state} />
									{/if}
									<!-- A check that's still ok means the problem came back once: it counts next time too. -->
								{/if}
								<span>First seen <Time at={p.firstSeenAt} /></span>
								{#if check && !more}
									<a href={checkPage(check.name)} class="link">
										Its check<span class="sr-only">{' '}{visible(p.text)}</span>
									</a>
								{/if}
								{#if !more && webLink(p.link)}
									<a href={webLink(p.link)} target="_blank" rel="noopener noreferrer" class="link">
										Read more<span class="sr-only">{' '}{visible(p.text)}</span>
									</a>
								{/if}
								{#if admin && check && !more}
									<Button size="small" onclick={() => mute(p, !check.muted)}>
										{check.muted ? 'Unmute' : 'Mute'}<span class="sr-only">{' '}{visible(p.text)}</span>
									</Button>
								{/if}
							</p>
							{#if !more && !check?.muted && seenOnce(p)}
								<p class="mt-1 text-sm text-ink-2">Seen once. It counts if it's there next time too.</p>
							{:else if !more && !p.checkId}
								<p class="mt-1 text-sm text-ink-2">
									It has no check of its own, because this monitor has as many as it can. It gets one when there's room.
								</p>
							{/if}
						</li>
					{/each}
				</ul>
			{:else if !monitor.lastRunAt}
				<Empty title="It hasn't been asked yet." />
			{:else if stale}
				<Empty title={monitor.lastOkAt ? 'It named no problems when it last answered.' : "It hasn't answered yet."} />
			{:else}
				<Empty title="The app says nothing is wrong." tone="ok" />
			{/if}
			{#if over.length}
				<details class="mt-2 border-t border-line">
					<summary class="py-2.5 text-sm font-semibold hover:bg-hover/60">
						{over.length}
						{over.length === 1 ? 'is' : 'are'} over
					</summary>
					<ul aria-label="Problems of {monitor.name} that are over">
						{#each over.slice(0, 10) as p (p.key)}
							<li class="border-t border-line py-2.5">
								<p class="wrap-anywhere">{visible(p.text)}</p>
								<p class="mt-0.5 text-sm text-ink-2">Over <Time at={p.overSince!} /></p>
							</li>
						{/each}
					</ul>
				</details>
			{/if}
		{/snippet}
	</Loadable>
</Section>
