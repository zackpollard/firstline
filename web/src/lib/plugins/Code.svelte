<!-- What the code of an installed plugin adds to Firstline, who uses that, and what it did when something went wrong. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call, type PluginDetail } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { CodeBlock, Empty, Glyph, Loadable, Section, Time } from '#lib/ui/index.ts';
	import { families } from './plugins.ts';

	let { plugin }: { plugin: PluginDetail } = $props();

	const runs = resource((signal) => call(api.GET('/api/v1/plugins/{id}/runs', { params: { path: { id: plugin.id } }, signal })), {
		on: ['settings.changed'],
		maxAge: 30_000 // no event says that the code did something
	});
	const kindOf = (kind: string) => plugin.provides.find((p) => p.kind === kind)?.name ?? kind;
	const lost = $derived(plugin.uses.filter((use) => use.gone));
</script>

{#snippet warn(text: string)}
	<p class="mt-1 flex max-w-prose gap-1.5 text-sm font-medium">
		<Glyph shape="warn" class="mt-[0.2em] text-warn" />{visible(text)}
	</p>
{/snippet}

<Section title="What its code adds">
	<ul class="divide-y divide-line border-y border-line">
		{#each plugin.provides as it (it.kind)}
			{const uses = $derived(plugin.uses.filter((use) => use.kind === it.kind && !use.gone))}
			{const family = $derived(families[it.family])}
			<li class="py-3">
				<p class="font-semibold wrap-anywhere">{visible(it.name)}</p>
				<p class="text-sm text-ink-2">
					{family?.one ?? it.family}{#if it.description}. {visible(it.description)}{/if}
				</p>
				<p class="mt-1 text-sm">
					{#if uses.length}
						You use it for <a class="link" href={resolve(family?.at ?? 'settings/plugins')}>
							{visible(
								listed(
									uses.map((use) => use.name),
									20
								)
							)}
						</a>.
					{:else}
						Nothing uses it yet.
						{#if plugin.enabled && !plugin.problem}
							<a class="link" href={resolve(family?.at ?? 'settings/plugins')}>{family?.start ?? 'Set one up'}</a>.
						{/if}
					{/if}
				</p>
				{#each uses.filter((use) => use.again) as use (use.name)}
					{@render warn(
						`Enter the login of ${use.name} again. What's there was entered for another file, so this one doesn't get it.`
					)}
				{/each}
			</li>
		{/each}
	</ul>
	{#each lost as use (use.name)}{@render warn(`${use.name} doesn't work, because this version doesn't add what it needs.`)}{/each}
</Section>

<Section
	title="What its code did"
	help="Only when it stopped with a mistake or wrote something down. The words are the plugin's own."
>
	<Loadable from={runs} rows={2}>
		{#snippet children(list)}
			{#if list.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each list as run, i (`${run.at} ${i}`)}
						<li class="py-3">
							<p class="flex flex-wrap items-baseline gap-x-3 text-sm">
								<span class={['font-semibold', run.crash && 'text-bad-text']}>
									{run.crash ? 'Stopped with a mistake' : 'Wrote something down'}
								</span>
								<span class="text-ink-2">
									{visible(kindOf(run.kind))}, {run.function}{run.other
										? `, in ${run.version === plugin.version ? `another file of ${run.version}` : run.version}`
										: ''},
									<Time at={run.at} />
								</span>
							</p>
							{#if run.crash}<CodeBlock class="mt-2" wrap label="The mistake" code={run.crash} />{/if}
							{#if run.crash && run.said}<p class="mt-2 text-sm text-ink-2">Before that it wrote:</p>{/if}
							{#if run.said}<CodeBlock class="mt-2" wrap label="What it wrote" code={run.said} />{/if}
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title="Nothing to read">Whatever the code did, it did without a mistake and wrote nothing down.</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>
