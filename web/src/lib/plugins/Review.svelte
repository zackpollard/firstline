<!--
  What somebody picks from a plugin's file, and what they enter for it. It installs the file, puts it in the
  place of an earlier one, or adds more from the one that's installed.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call, type PluginDetail, type PluginField, type PluginItem } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { listed, plural, visible } from '#lib/format.ts';
	import { resolve } from '$app/paths';
	import { engineSecrets } from '#lib/people/publishing.ts';
	import { Checkbox, Choice, Field, Form, form, Glyph, Input, invalid, PasswordInput, Section, Select } from '#lib/ui/index.ts';
	import {
		canAdd,
		canReplace,
		countOf,
		fieldsFor,
		fitsNow,
		keyOf,
		needsRequest,
		kinds,
		order,
		orderFor,
		replacing,
		spoken,
		isAgain,
		startWith,
		stepOf,
		titleOf,
		usedFor,
		type Looked
	} from './plugins.ts';
	import Preview from './Preview.svelte';

	interface Props {
		/** Doesn't change while this is on screen. Use `{#key}` for another one. */
		look: Looked;
		/** The file that the look is about. */
		file: () => Promise<string>;
		ondone: (installed: PluginDetail) => unknown;
		/** Somebody changed the plugin since this look, so nothing was saved. */
		onoutdated?: (error: ApiError) => Promise<unknown>;
		oncancel?: () => void;
	}
	let { look, file, ondone, onoutdated, oncancel }: Props = $props();

	const step = untrack(() => stepOf(look));
	/** Whether there's more in it than newer ones of what somebody kept. */
	const addable = $derived(look.items.some(canAdd));
	let installed: PluginDetail | undefined;
	const wanted = form(
		untrack(() => startWith(look)),
		async (values) => {
			if (step === 'more' && !countOf(look, values))
				throw invalid('picks', addable ? 'Tick something first.' : 'Choose what to replace first.');
			const body = orderFor(look, await file(), values);
			try {
				installed = look.installed
					? await call(
							api.PUT('/api/v1/plugins/{id}', {
								params: { path: { id: look.id } },
								body: { ...body, installed: look.installedSha256 }
							})
						)
					: await call(api.POST('/api/v1/plugins', { body }));
			} catch (error) {
				if (error instanceof ApiError && [404, 409].includes(error.status)) await onoutdated?.(error);
				throw error;
			}
		}
	);

	/** Whether something was ticked or typed that would be lost. */
	export const changed = () => wanted.dirty;

	// A request may only send a secret that has an entry, to the hosts in it. Its value can be here or in another store.
	const catalog = resource((signal) => call(api.GET('/api/v1/requests', { signal })), { on: ['settings.changed'] });
	const stored = resource((signal) => call(api.GET('/api/v1/secrets', { signal })), { on: ['settings.changed'] });
	const NEW = '';
	const usable = $derived(
		(catalog.data?.secrets ?? []).filter(
			(s) => s.hosts?.length && !engineSecrets.has(s.name) && (s.store || !stored.data || stored.data.includes(s.name))
		)
	);
	const nowhere = $derived(
		(catalog.data && stored.data ? stored.data : []).filter(
			(name) => !engineSecrets.has(name) && !usable.some((s) => s.name === name)
		)
	);
	const secrets = $derived([
		{ value: NEW, label: 'Enter a new one' },
		...usable.map((s) => ({ value: s.name, label: `${s.name}, stored for ${listed(s.hosts!, 3)}` }))
	]);

	const shown = $derived(look.items.filter((item) => item.itemId === '' || item.state === 'newer'));
	const same = $derived(look.items.filter((item) => !shown.includes(item)));
	const count = $derived(countOf(look, wanted.values));
	const fields = $derived(fieldsFor(look, wanted.values));
	const submit = $derived(
		step === 'install'
			? 'Install it' // the heading names it, and a name can be longer than a phone is wide
			: step === 'update'
				? isAgain(look)
					? 'Install it again'
					: look.doubts.length
						? `Replace ${look.installed} with this file`
						: `Update to ${look.version}`
				: `${addable ? 'Add' : 'Replace'} ${(count || shown.length) === 1 ? 'it' : 'them'}`
	);
	const what: Record<PluginItem['kind'], string> = {
		request: 'What it sends',
		runbook: 'Read it',
		checkRule: 'What it does',
		monitor: 'What counts as a problem',
		toolServer: 'What it connects to'
	};
	const starts: Record<PluginItem['kind'], string> = {
		request: 'A request waits for your approval each time, until you change that.',
		runbook: 'A runbook is a draft until somebody has read it and takes it over.',
		checkRule: 'A check rule counts at once.',
		monitor: 'An app report starts turned off. Open it afterwards to try it under Edit and turn it on.',
		toolServer: 'A tool server starts switched off.'
	};
	const help = $derived(
		[
			'What you add is a copy that you can change.',
			...order.filter((kind) => shown.some((item) => item.kind === kind)).map((kind) => starts[kind])
		].join(' ')
	);
	// Two files can have the same version.
	const versions = $derived(
		look.version === look.installed
			? { old: 'the file you have', next: 'this file' }
			: { old: look.installed, next: look.version }
	);
	const components = $derived([
		{ value: '', label: 'No component' },
		...(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name }))
	]);
	const severalRules = $derived(look.items.filter((item) => item.kind === 'checkRule').length > 1);
</script>

{#snippet about(item: PluginItem)}
	{#if item.kind === 'monitor'}
		<p class="mt-1.5 max-w-prose text-sm wrap-anywhere whitespace-pre-wrap text-ink-2">{visible(item.preview)}</p>
	{:else}
		<Preview text={item.preview} label={titleOf(item)} what={what[item.kind]} />
	{/if}
	{@render watch(item)}
{/snippet}

{#snippet watch(item: PluginItem)}
	{#each item.notes as note (note)}
		<p class="mt-1.5 flex max-w-prose gap-1.5 text-sm"><Glyph shape="warn" class="mt-[0.2em] text-warn" />{visible(note)}</p>
	{/each}
	{#if item.kind === 'checkRule'}<p class="mt-1.5 max-w-prose text-sm text-ink-2">{visible(fitsNow(item, severalRules))}</p>{/if}
{/snippet}

{#snippet used(field: PluginField)}
	<p class="-mt-3 text-sm wrap-anywhere text-ink-2">{visible(usedFor(look, wanted.values, field))}</p>
{/snippet}

{#snippet more(item: PluginItem)}
	{const choice = $derived(wanted.values.choices[keyOf(item)]!)}
	{#if item.kind === 'checkRule' && choice.add}
		<div class="mt-3 max-w-sm">
			<Field label="Its checks belong to">
				<Select bind:value={choice.componentId} options={components} />
			</Field>
		</div>
	{:else if item.kind === 'toolServer' && (choice.add || choice.replace)}
		<Checkbox
			class="mt-3"
			bind:checked={choice.suggested}
			label="Let its tools do what the plugin suggests"
			help={choice.replace
				? 'Without this, they can do what you let them do now. At another address, each one counts as dangerous. Your policy decides about those, and the usual one refuses them.'
				: 'Without this, each of its tools counts as dangerous. Your policy decides about those, and the usual one refuses them. You can change that later.'}
		/>
	{/if}
{/snippet}

<Form
	of={wanted}
	guard
	{submit}
	blocked={(look.cannotRun && "Its code can't run here") ||
		(step === 'more' && !shown.some((item) => canAdd(item) || canReplace(item)) && 'Nothing here can be added now')}
	ondone={() => ondone(installed!)}
	{oncancel}
>
	{#if look.items.length && (step === 'install' || shown.length)}
		<Section
			title={step === 'install'
				? 'What you want from it'
				: step === 'update'
					? 'New and changed'
					: addable
						? 'More from it'
						: 'What you kept'}
			{help}
		>
			<div class="space-y-7">
				{#each order as kind (kind)}
					{const items = $derived(shown.filter((item) => item.kind === kind))}
					{#if items.length}
						<div>
							<h3 class="mb-1 font-semibold text-ink-2">{items.length > 1 ? kinds[kind].many : kinds[kind].one}</h3>
							<ul class="divide-y divide-line border-y border-line">
								{#each items as item (item.name)}
									{const choice = $derived(wanted.values.choices[keyOf(item)]!)}
									{const needs = $derived(needsRequest(look, wanted.values, item))}
									<li class="py-3.5">
										{#if needs && !item.problem}<p class="mb-1 text-sm font-medium">
												Pick the request {item.request} from this plugin first.
											</p>{/if}
										{#if canReplace(item)}
											<Field
												group
												label={visible(titleOf(item))}
												help={item.changed ? 'You or somebody else changed it here.' : 'Nobody changed it here.'}
											>
												<Choice
													bind:value={() => !needs && choice.replace, (v) => (choice.replace = !!v)}
													options={[
														{ value: false, label: 'Keep the one you have' },
														{
															value: true,
															label: `Replace it with the one from ${versions.next}`,
															help: replacing[item.kind],
															disabled: needs
														}
													]}
												/>
											</Field>
											{#if item.now}<Preview folded text={item.now} label={titleOf(item)} what="What you have now" />{/if}
											{#if item.before}
												<Preview folded text={item.before} label={titleOf(item)} what="What it was in {versions.old}" />
											{/if}
											<Preview
												folded
												text={`${item.kind === 'monitor' ? item.name : item.title}\n${item.preview}`}
												label={titleOf(item)}
												what="What it is in {versions.next}"
											/>
											{@render watch(item)}
											{@render more(item)}
										{:else}
											<Checkbox
												bind:checked={() => !needs && choice.add, (v) => (choice.add = !!v)}
												disabled={!canAdd(item) || needs}
												label={visible(titleOf(item))}
												help={item.kind === 'request' ? visible(item.title) : ''}
											>
												{#if item.problem}
													<p class="mt-1 flex max-w-prose gap-1.5 text-sm font-medium">
														<Glyph shape="stop" class="mt-[0.2em] text-ink-2" />{visible(item.problem)}
													</p>
												{/if}
												{@render about(item)}
												{@render more(item)}
											</Checkbox>
										{/if}
									</li>
								{/each}
							</ul>
						</div>
					{/if}
				{/each}
			</div>
		</Section>
	{/if}
	{#if step === 'update' && (same.length || look.left.length)}
		<div class="max-w-prose space-y-2 text-ink-2">
			{#if same.length}<p>Not changed by this version: {visible(listed(same.map(spoken), 20))}.</p>{/if}
			{#if look.left.length}
				<p>
					No longer in it: {visible(listed(look.left.map(spoken), 20))}. {look.left.length > 1
						? 'You keep them, and they stay'
						: 'You keep it, and it stays'} on the plugin's page.
				</p>
			{/if}
		</div>
	{/if}

	{#if fields.length}
		<Section title="What it needs to know" class="mt-5">
			<div class="max-w-xl space-y-5">
				{#each fields as field (field.name)}
					{#if field.type === 'secret'}
						{const answer = $derived(wanted.values.secrets[field.name]!)}
						{const options = $derived(
							field.choose && !usable.some((s) => s.name === field.value)
								? [...secrets, { value: field.value, label: `${field.value}, stored` }]
								: secrets
						)}
						{#if options.length > 1}
							<Field
								name={answer.use === NEW ? undefined : `secrets.${field.name}`}
								label={visible(field.label)}
								help={field.help && visible(field.help)}
							>
								<Select bind:value={answer.use} {options} />
							</Field>
						{/if}
						{#if answer.use === NEW}
							<Field
								name="secrets.{field.name}"
								label={options.length > 1 ? `New ${visible(field.label)}` : visible(field.label)}
								help={options.length > 1 || !field.help
									? 'Firstline keeps it sealed and never shows it again.'
									: visible(field.help)}
							>
								<PasswordInput autocomplete="off" bind:value={answer.value} />
							</Field>
							{#if nowhere.length}
								<p class="text-sm text-ink-2">
									{listed(nowhere, 5)}
									{nowhere.length > 1
										? 'are stored too, but no request may send them'
										: 'is stored too, but no request may send it'}
									yet. That's up to Secret access under
									<a class="link" href={resolve('settings/secrets')} target="_blank">Secrets</a>.
								</p>
							{/if}
						{/if}
						{@render used(field)}
					{:else}
						<Field
							name="values.{field.name}"
							label={visible(field.label)}
							optional={!field.required}
							help={field.help && visible(field.help)}
						>
							<Input
								type={field.type === 'url' ? 'url' : 'text'}
								mono={field.type === 'url'}
								autocomplete="off"
								bind:value={wanted.values.values[field.name]}
							/>
						</Field>
						{@render used(field)}
					{/if}
				{/each}
			</div>
		</Section>
	{/if}
	{#if step === 'install' && look.items.length && !count}
		<p class="text-ink-2">Nothing is ticked. You can add {plural(look.items.length, 'thing')} later on the plugin's page.</p>
	{/if}
</Form>
