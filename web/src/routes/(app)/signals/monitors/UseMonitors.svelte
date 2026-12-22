<!-- Lets monitors that still run beside another tool count for real, and says what's left to do for the ones that can't yet. -->
<script lang="ts">
	import { api, call, type Check, type Monitor } from '#lib/api/index.ts';
	import { effectiveImpact } from '#lib/config/checks.ts';
	import { loadChecks } from '#lib/config/load.ts';
	import { shared } from '#lib/data/index.ts';
	import { plural } from '#lib/format.ts';
	import { Button, Checkbox, Dialog, Form, form, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		monitors: readonly Pick<Monitor, 'id' | 'name' | 'checkId'>[];
		ondone: () => Promise<unknown>;
	}
	let { open = $bindable(), monitors, ondone }: Props = $props();

	const checks = loadChecks();
	/** How many will count in full, and which won't. */
	const effects = $derived.by(() => {
		const list = checks.data;
		if (!list) return;
		const namesOf = (which: (check: Check) => boolean) =>
			monitors.filter((m) => list.some((c) => c.id === m.checkId && which(c))).map((m) => m.name);
		const silent = namesOf((c) => effectiveImpact(c) === 'none');
		const loose = namesOf((c) => !c.componentId && effectiveImpact(c) !== 'none');
		const limits = [
			{
				names: loose,
				says:
					shared.settings.data?.correlation.unmapped === 'ignore'
						? 'No component yet, so no incident opens and nothing shows on the status page.'
						: 'No component yet. Incidents open, but nothing shows on the status page.'
			},
			{ names: silent, says: 'Set to have no impact, so no incident opens.' }
		];
		return { full: monitors.length - silent.length - loose.length, limits: limits.filter(({ names }) => names.length) };
	});

	/** What's still to do, once for all the monitors that it's about. */
	let left = $state.raw<{ note: string; used: boolean; names: string[] }[]>([]);
	let used = $state(0);
	const it = form({ muteOld: true }, async ({ muteOld }) => {
		const list = await call(api.POST('/api/v1/monitors/use', { body: { ids: monitors.map((m) => m.id), muteOld } }));
		used = list.filter((m) => m.used).length;
		left = [...Map.groupBy(list, (m) => m.note ?? '')]
			.filter(([note]) => note)
			.map(([note, about]) => ({ note, used: about[0]!.used, names: about.map((m) => m.name) }))
			.toSorted((a, b) => Number(a.used) - Number(b.used));
		await ondone();
		if (left.length) return;
		toast.ok(used === 1 ? `${list[0]!.name} counts now.` : `${plural(used, 'monitor')} count now.`);
		open = false;
	});
</script>

{#snippet about(names: readonly string[], says: string, before = '')}
	<li class="py-3">
		<p class="font-semibold">{before}{names.length > 3 ? plural(names.length, 'monitor') : names.join(', ')}</p>
		<p class="mt-0.5 text-ink-2">{says}</p>
		{#if names.length > 3}
			<details class="mt-1.5 text-sm text-ink-2" open={!!left.length}>
				<summary class="cursor-pointer">Which ones</summary>
				{names.join(', ')}
			</details>
		{/if}
	</li>
{/snippet}

<Dialog
	bind:open
	title={left.length
		? used
			? 'Nearly done'
			: 'Nothing changed'
		: `Use ${monitors.length === 1 ? monitors[0]!.name : plural(monitors.length, 'monitor')}?`}
>
	{#if left.length}
		<p>{used ? `${plural(used, 'monitor')} ${used === 1 ? 'counts' : 'count'} now.` : 'None of them count yet.'}</p>
		<ul class="mt-4 divide-y divide-line border-y border-line">
			{#each left as { note, used, names } (note)}
				{@render about(names, note, used ? '' : 'Not used yet: ')}
			{/each}
		</ul>
		<Button class="mt-5" look="primary" onclick={() => void (open = false)}>Done</Button>
	{:else}
		<Form of={it} submit={monitors.length === 1 ? 'Use it' : 'Use them'} oncancel={() => (open = false)}>
			{#if effects?.full}
				<p>
					From now on {monitors.length === 1 ? 'it' : effects.limits.length ? `${effects.full} of them` : 'they'}
					{effects.full === 1
						? "opens incidents and counts for its component, also on the status page if that's shown there."
						: 'open incidents and count for their components, also on the status page if those are shown there.'}
				</p>
			{/if}
			{#if effects?.limits.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each effects.limits as { names, says } (says)}{@render about(names, says)}{/each}
				</ul>
			{/if}
			<Checkbox
				bind:checked={it.values.muteOld}
				label="Mute the old {monitors.length === 1 ? 'check' : 'checks'}"
				help="Otherwise the same trouble is reported twice. In the other tool, stop {monitors.length === 1
					? 'it'
					: 'them'} whenever you like."
			/>
		</Form>
	{/if}
</Dialog>
