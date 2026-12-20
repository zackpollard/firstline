<!-- What's worth a page, what may wake someone, and how often it nags. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import type { PagingSettings } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { adminsOnly, saveSettings, withSpokenLimits } from '#lib/people/settings.ts';
	import { DurationInput, Field, Form, form, Section, Select, toast } from '#lib/ui/index.ts';

	let { settings }: { settings: PagingSettings } = $props();

	// The API counts minutes here and the control seconds.
	const when = form(
		untrack(() => ({
			...{ onOpenSeverity: settings.onOpenSeverity, alwaysSeverity: settings.alwaysSeverity },
			...{
				unresolvedMinutes: (settings.unresolvedMinutes * 60) as number | null,
				remindMinutes: (settings.remindMinutes * 60) as number | null
			}
		})),
		async ({ unresolvedMinutes, remindMinutes, ...values }) => {
			const minutes = (seconds: number | null) => Math.round((seconds ?? 0) / 60);
			const next = { ...values, unresolvedMinutes: minutes(unresolvedMinutes), remindMinutes: minutes(remindMinutes) };
			await withSpokenLimits(60, () => saveSettings('paging', next));
			toast.ok('Saved. Pages that are out already follow it too.');
		}
	);
	const ready = $derived(shared.overview.data?.responder.ready);
	const opens = [
		{ value: 'auto' as const, label: 'Automatic: depends on the responder' },
		{ value: 'minor' as const, label: 'Every incident' },
		{ value: 'major' as const, label: 'Major and critical ones' },
		{ value: 'critical' as const, label: 'Critical ones only' },
		{ value: 'never' as const, label: 'None, unless the responder asks' }
	];
	const always = [
		{ value: 'minor' as const, label: 'Every incident' },
		{ value: 'major' as const, label: 'Major and critical ones' },
		{ value: 'critical' as const, label: 'Critical ones only' },
		{ value: 'never' as const, label: 'None' }
	];
	const link = 'link';
</script>

{#snippet opensHelp()}
	{#if when.values.onOpenSeverity === 'auto'}
		While the responder is ready, only critical incidents page as they open, because it looks at the rest first. While it isn't,
		major ones page too.
		{#if ready !== undefined}Right now it {ready
				? 'is ready, so only critical ones page'
				: "isn't ready, so major and critical ones page"}.{/if}
	{:else}
		The same whether the responder is ready or not.
	{/if}
{/snippet}
{#snippet alwaysHelp()}
	An urgent page ignores everyone's hours. So does one about a component that's marked to always page, and the responder can ask
	for one when it has to.
{/snippet}

<Section
	title="Paging"
	help="The responder asks for a person when it needs one. These are the pages that go out whatever it thinks."
>
	<Form of={when} look={when.dirty ? 'primary' : 'plain'} submit="Save paging" blocked={adminsOnly()}>
		<Field name="onOpenSeverity" label="Page as soon as these open" help={opensHelp}>
			<Select bind:value={when.values.onOpenSeverity} options={opens} />
		</Field>
		<Field name="alwaysSeverity" label="Urgent, so they may wake someone" help={alwaysHelp}>
			<Select bind:value={when.values.alwaysSeverity} options={always} />
		</Field>
		<Field name="unresolvedMinutes" label="Page when an incident is still open after" help="0 turns this off.">
			<DurationInput bind:value={when.values.unresolvedMinutes} in={[60, 3600]} />
		</Field>
		<Field
			name="remindMinutes"
			label="Page again after someone acknowledged"
			help="Only for urgent ones that are still going on, and for questions nobody answered. Writing anything in the incident starts the wait over. 0 turns this off."
		>
			<DurationInput bind:value={when.values.remindMinutes} in={[60, 3600]} />
		</Field>
	</Form>
	<p class="mt-8 border-t border-line pt-4 text-ink-2">
		Who gets these pages is set under On call: <a class={link} href={resolve('on-call/escalation')}>escalation</a>,
		<a class={link} href={resolve('on-call/rotas')}>rotas</a> and <a class={link} href={resolve('on-call/channels')}>channels</a>.
	</p>
</Section>
