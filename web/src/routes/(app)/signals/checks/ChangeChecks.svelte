<!-- Changes several checks at once. Every field starts at "leave as it is", so nothing changes by accident. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type Check } from '#lib/api/index.ts';
	import { bulkEdit, type BulkValues } from '#lib/config/checks.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { listed, plural, visible } from '#lib/format.ts';
	import { Dialog, DurationInput, Field, Form, form, invalid, Picker, Select, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		checks: readonly Check[];
		/** The component they all look like, to start with. */
		likely?: string | undefined;
		ondone: () => Promise<unknown>;
	}
	let { open = $bindable(), checks, likely, ondone }: Props = $props();

	const start: BulkValues = untrack(() => ({
		changeComponent: checks.every((c) => !c.componentId) ? 'set' : 'keep',
		componentId: likely ?? null,
		impact: 'keep',
		grace: 'keep',
		graceSeconds: null,
		muted: 'keep'
	}));
	const it = untrack(() =>
		form(start, async (values) => {
			if (values.changeComponent === 'set' && !values.componentId) throw invalid('edit.componentId', 'Choose a component.');
			if (values.grace === 'set' && values.graceSeconds === null) throw invalid('edit.graceSeconds', 'Say how long.');
			const edit = bulkEdit(values);
			if (!Object.keys(edit).length) throw invalid('edit', 'Nothing would change yet.');
			await call(api.PATCH('/api/v1/checks', { body: { ids: checks.map((c) => c.id), edit } }));
			const where = edit.componentId ? ` to ${names.component(edit.componentId)}` : '';
			toast.ok(where ? `${plural(checks.length, 'check')} moved${where}.` : `${plural(checks.length, 'check')} changed.`);
			await ondone();
		})
	);
</script>

<Dialog
	bind:open
	title="Change {plural(checks.length, 'check')}"
	description={listed(
		checks.map((c) => visible(c.name)),
		5
	)}
>
	<Form of={it} submit="Change {plural(checks.length, 'check')}" ondone={() => (open = false)} oncancel={() => (open = false)}>
		<Field label="Component">
			<Select
				bind:value={it.values.changeComponent}
				options={[
					{ value: 'keep', label: 'Leave as it is' },
					{ value: 'set', label: 'Move to another one' },
					{ value: 'none', label: 'No component' }
				]}
			/>
		</Field>
		{#if it.values.changeComponent === 'set'}
			<Field name="edit.componentId" label="Move to">
				<Picker
					bind:value={it.values.componentId}
					options={(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name, help: c.description }))}
				/>
			</Field>
		{/if}
		<Field name="edit.impact" label="When one fires">
			<Select
				bind:value={it.values.impact}
				options={[
					{ value: 'keep', label: 'Leave as it is' },
					{ value: 'source', label: 'Follow the source' },
					{ value: 'outage', label: "It's an outage" },
					{ value: 'degraded', label: "It's degraded" },
					{ value: 'none', label: 'It has no impact' }
				]}
			/>
		</Field>
		<Field label="Wait before it counts">
			<Select
				bind:value={it.values.grace}
				options={[
					{ value: 'keep', label: 'Leave as it is' },
					{ value: 'usual', label: 'As long as usual' },
					{ value: 'set', label: 'Another length' }
				]}
			/>
		</Field>
		{#if it.values.grace === 'set'}
			<Field name="edit.graceSeconds" label="How long"><DurationInput bind:value={it.values.graceSeconds} /></Field>
		{/if}
		<Field name="edit.muted" label="Muted" help="A muted check is recorded, but never changes a status or opens an incident.">
			<Select
				bind:value={it.values.muted}
				options={[
					{ value: 'keep', label: 'Leave as it is' },
					{ value: 'yes', label: 'Mute' },
					{ value: 'no', label: 'Unmute' }
				]}
			/>
		</Field>
		<p class="text-sm text-ink-2">The rules leave these checks alone from then on.</p>
	</Form>
</Dialog>
