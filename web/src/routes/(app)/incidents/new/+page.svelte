<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, call, type Incident, type IncidentComponent } from '#lib/api/index.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { openingPages } from '#lib/room/incident.ts';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import PrivateWarning from '#lib/parts/PrivateWarning.svelte';
	import PublicPreview from '#lib/room/PublicPreview.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { Checkbox, Choice, Field, Form, form, Input, PageHeader, Picker, Select, Textarea, toast } from '#lib/ui/index.ts';
	import { options } from '#lib/words.ts';
	import { affects } from './affects.ts';

	type Impact = IncidentComponent['impact'];
	type Visibility = 'auto' | 'public' | 'internal';

	const report = form(
		{
			title: '',
			severity: 'major' as Incident['severity'],
			components: [] as string[],
			impacts: {} as Record<string, Impact>,
			visibility: 'auto' as Visibility,
			update: '',
			respond: true
		},
		async ({ title, severity, components, impacts, visibility, update, respond }) => {
			const incident = await call(
				api.POST('/api/v1/incidents', {
					body: {
						title,
						severity,
						components: components.map((componentId) => ({ componentId, impact: impacts[componentId] ?? 'outage' })),
						...(visibility !== 'auto' && { public: visibility === 'public' }),
						...(isPublic && update.trim() && { update })
					}
				})
			).catch((error: unknown) => {
				// The server calls it the body of the update.
				throw error instanceof ApiError ? error.withFields((field) => (field === 'body' ? 'update' : field)) : error;
			});
			// The incident is open by now, so trouble with the responder is told beside it and not as a failed form.
			if (respond && ready) {
				await call(api.POST('/api/v1/incidents/{id}/run', { params: { path: { id: incident.id } } })).catch(
					toast.error.bind(toast)
				);
			}
			toast.ok(`#${incident.number} is open.`);
			await goto(resolve(`incidents/${incident.number}`));
		}
	);
	const values = $derived(report.values);

	const all = $derived(shared.components.data ?? []);
	const chosen = $derived(all.filter((c) => values.components.includes(c.id)));
	const isPublic = $derived(values.visibility === 'public' || (values.visibility === 'auto' && chosen.some((c) => c.public)));
	const ready = $derived(shared.overview.data?.responder.ready === true && shared.settings.data?.responder.enabled !== false);

	const pages = $derived(
		openingPages({
			severity: values.severity,
			paging: shared.settings.data?.paging,
			responderReady: ready,
			affected: chosen
		})
	);

	// Enough of an incident for the preview, before there is one.
	const parts = $derived(
		values.components.map((componentId) => ({ componentId, impact: values.impacts[componentId] ?? 'outage' }))
	);
	const says = $derived(values.update.trim() || affects(parts, all));
</script>

<PageHeader
	title="Open an incident"
	lede="For something the checks missed, or that people should know about."
	back={{ href: resolve('incidents'), label: 'Incidents' }}
/>

{#if session.can('responder')}
	<Form of={report} submit="Open incident" oncancel={() => void goto(resolve('incidents'))} guard>
		<div class="grid grid-cols-1 items-start gap-x-12 gap-y-6 lg:grid-cols-2">
			<div class="flex min-w-0 flex-col gap-6">
				<Field name="title" label="What's wrong?" help="For people signed in here. Outsiders don't see this text.">
					<Input bind:value={report.values.title} placeholder="Films won't play on the television" autofocus />
				</Field>
				<Field name="components" label="What does it affect?" optional>
					<Picker
						multiple
						bind:value={report.values.components}
						options={all.map((c) => ({ value: c.id, label: c.name, help: c.public ? 'On the status page' : 'Internal' }))}
					/>
				</Field>
				{#if values.components.length}
					<ul class="divide-y divide-line border-y border-line">
						{#each values.components as id (id)}
							<li class="flex items-center justify-between gap-4 py-2">
								<span class="min-w-0 truncate font-semibold">{names.component(id)}</span>
								<Select
									label="How {names.component(id)} is"
									bind:value={() => report.values.impacts[id] ?? 'outage', (impact) => (report.values.impacts[id] = impact)}
									options={[
										{ value: 'outage', label: 'Down' },
										{ value: 'degraded', label: 'Degraded' }
									]}
									class="w-40"
								/>
							</li>
						{/each}
					</ul>
				{/if}
				<Field name="severity" label="How bad is it?" group>
					<Choice bind:value={report.values.severity} options={options('severity')} />
					{#if pages}<p class="mt-2 font-semibold">{pages}</p>{/if}
				</Field>
				<Checkbox
					bind:checked={report.values.respond}
					disabled={!ready}
					label="Put the responder on it"
					help={ready
						? 'It starts looking as soon as the incident is open.'
						: "The responder isn't ready, so this one is for people."}
				/>
			</div>

			<div class="flex min-w-0 flex-col gap-6">
				<Field name="public" label="Who can see it?" group>
					<Choice
						bind:value={report.values.visibility}
						options={[
							{
								value: 'auto',
								label: 'Decide by what it affects',
								help: chosen.length
									? `It will be ${isPublic ? 'on the status page' : 'internal'}, because ${isPublic ? 'something' : 'nothing'} it affects is public.`
									: 'On the status page as soon as it affects something that is.'
							},
							{ value: 'public', label: 'Everyone', help: 'On the status page, whatever it affects.' },
							{ value: 'internal', label: 'Only people signed in here' }
						]}
					/>
				</Field>
				{#if isPublic}
					<Field
						name="update"
						label="First public update"
						optional
						help="Left empty, it says which public components have a problem."
					>
						<Textarea bind:value={report.values.update} rows={3} />
					</Field>
					<PrivateWarning text={values.update} />
					<PublicPreview incident={{ publicTitle: '', components: parts, status: 'investigating' }} text={says} />
				{/if}
			</div>
		</div>
	</Form>
{:else}
	<NeedsRole role="responder" what="Opening incidents" />
{/if}
