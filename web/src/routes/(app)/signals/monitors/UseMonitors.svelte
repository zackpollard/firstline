<!-- Lets monitors that still run beside another tool count for real, and says what's left to do for the ones that can't yet. -->
<script lang="ts">
	import { api, call, type Monitor } from '#lib/api/index.ts';
	import { plural } from '#lib/format.ts';
	import { Button, Checkbox, Dialog, Form, form, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		monitors: readonly Pick<Monitor, 'id' | 'name'>[];
		ondone: () => Promise<unknown>;
	}
	let { open = $bindable(), monitors, ondone }: Props = $props();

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
				<li class="py-3">
					<p class="font-semibold">
						{used ? '' : 'Not used yet: '}{names.length > 3 ? plural(names.length, 'monitor') : names.join(', ')}
					</p>
					<p class="mt-0.5 text-ink-2">{note}</p>
					{#if names.length > 3}<p class="mt-1.5 text-sm text-ink-2">{names.join(', ')}</p>{/if}
				</li>
			{/each}
		</ul>
		<Button class="mt-5" look="primary" onclick={() => void (open = false)}>Done</Button>
	{:else}
		<Form of={it} submit={monitors.length === 1 ? 'Use it' : 'Use them'} oncancel={() => (open = false)}>
			<p>
				From now on {monitors.length === 1 ? 'it opens' : 'they open'} incidents and {monitors.length === 1 ? 'counts' : 'count'} for
				{monitors.length === 1 ? 'its component' : 'their components'}, also on the status page.
			</p>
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
