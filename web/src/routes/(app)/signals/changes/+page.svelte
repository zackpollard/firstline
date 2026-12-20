<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import { api, call, type Change } from '#lib/api/index.ts';
	import { dayKey } from '#lib/config/schedule.ts';
	import { recordChange } from '#lib/config/setup.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { clockTime, dayName, visible, webLink } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		CodeBlock,
		Dialog,
		Empty,
		Field,
		Form,
		form,
		Input,
		Loadable,
		PageTitle,
		Picker,
		Section,
		Textarea,
		toast
	} from '#lib/ui/index.ts';

	const changes = resource((signal) => call(api.GET('/api/v1/changes', { signal })));
	const days = $derived([...Map.groupBy(changes.data ?? [], (c) => dayKey(c.occurredAt))].map(([key, list]) => ({ key, list })));

	let adding = $state(false);
	const blank = () => ({ kind: 'config', title: '', body: '', components: [] as string[] });
	const it = form(blank(), async (values) => {
		await call(api.POST('/api/v1/changes', { body: { ...values, author: session.user.name } }));
		toast.ok('Change recorded.');
		await changes.refresh();
	});
</script>

<PageTitle title="Changes · Signals" />

{#snippet names(change: Change)}
	{#each change.components as slug, i (slug)}
		{const component = $derived(shared.components.data?.find((c) => c.slug === slug))}{i ? ', ' : ''}{#if component}<a
				href={resolve(`components/${component.id}`)}
				class="link"
			>
				{component.name}
			</a>{:else}{slug}{/if}{/each}
{/snippet}

{#snippet record()}
	<Button look="primary" icon={Plus} needs="responder" onclick={() => void (adding = true)}>Record a change</Button>
{/snippet}

<Section
	title="Changes"
	help="Deploys and other changes of the last 30 days. Something that just changed is often why something broke, so the responder looks here first."
>
	{#snippet actions()}{#if days.length}{@render record()}{/if}{/snippet}
	<Loadable from={changes}>
		{#snippet children()}
			{#each days as day (day.key)}
				<section
					class="border-t border-line py-4 md:grid md:grid-cols-[12rem_minmax(0,1fr)] md:gap-x-6"
					aria-label={dayName(day.list[0]!.occurredAt)}
				>
					<h3 class="mb-2 text-lg">{dayName(day.list[0]!.occurredAt)}</h3>
					<ul class="space-y-3.5">
						{#each day.list as change (change.id)}
							<li class="grid grid-cols-[3.25rem_minmax(0,1fr)] gap-x-3">
								<span class="figures text-ink-2">{clockTime(change.occurredAt)}</span>
								<div class="min-w-0">
									<p class="break-words">
										{const link = $derived(webLink(change.url))}
										{#if link}<a href={link} target="_blank" rel="noopener noreferrer" class="link font-semibold">
												{visible(change.title)}
											</a>{:else}<span class="font-semibold">{visible(change.title)}</span>{/if}
									</p>
									<p class="text-sm text-ink-2">
										{visible(change.kind)}{#if change.author}, by {visible(change.author)}{/if}{#if change.components.length}, on {@render names(
												change
											)}{/if}
									</p>
									{#if change.body}<p class="mt-1 max-w-prose break-words whitespace-pre-line">{visible(change.body)}</p>{/if}
								</div>
							</li>
						{/each}
					</ul>
				</section>
			{:else}
				<Empty title="Nothing recorded in the last 30 days">
					Have your deploys tell Firstline, as below, or record a change by hand.
					{#snippet actions()}{@render record()}{/snippet}
				</Empty>
			{/each}
		{/snippet}
	</Loadable>
</Section>

<Section title="Record them automatically" class="mt-10">
	<p class="mb-4 max-w-prose">
		Add this to whatever deploys your things. It needs a token that may record changes{#if session.can('admin')}, from
			<a href={resolve('settings/tokens')} class="link">Settings, API tokens</a>{:else}, which an admin can make{/if}. Components
		go by their short names.
	</p>
	<CodeBlock label="Record a change" title code={recordChange()} wrap class="max-w-3xl" />
</Section>

<Dialog
	bind:open={adding}
	title="Record a change"
	description="For something you did by hand, so an incident later today makes sense."
>
	<Form
		of={it}
		submit="Record it"
		ondone={() => {
			adding = false;
			it.reset(blank());
		}}
		oncancel={() => (adding = false)}
	>
		<Field name="title" label="What changed?"><Input bind:value={it.values.title} /></Field>
		<Field name="components" label="On" optional>
			<Picker
				multiple
				bind:value={it.values.components}
				options={(shared.components.data ?? []).map((c) => ({ value: c.slug, label: c.name }))}
			/>
		</Field>
		<Field name="kind" label="Kind" help="One word, such as deploy, config or hardware.">
			<Input bind:value={it.values.kind} />
		</Field>
		<Field name="body" label="Details" optional><Textarea bind:value={it.values.body} /></Field>
	</Form>
</Dialog>
