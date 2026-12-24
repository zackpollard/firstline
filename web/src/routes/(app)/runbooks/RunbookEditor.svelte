<!-- Writes a runbook. Wide screens show the result beside the text; narrower ones switch between the two. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type Check, type Runbook } from '#lib/api/index.ts';
	import Chips from '#lib/config/Chips.svelte';
	import Reach from '#lib/config/Reach.svelte';
	import { startingText } from '#lib/config/runbooks.ts';
	import { shared } from '#lib/data/index.ts';
	import { slugify } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Field, Form, form, Input, Markdown, Picker, Section, TagInput, Textarea, toast } from '#lib/ui/index.ts';

	interface Props {
		runbook?: Runbook | undefined;
		/** The component a new one is about. */
		about?: { slug: string; name: string } | undefined;
		checks: readonly Check[];
		ondone: (saved: Runbook) => void;
		oncancel: () => void;
	}
	let { runbook, about, checks, ondone, oncancel }: Props = $props();

	const start = untrack(() => ({
		title: runbook?.title ?? about?.name ?? '',
		slug: runbook?.slug ?? slugify(about?.name ?? ''),
		body: runbook?.body ?? startingText,
		components: runbook?.components ?? (about ? [about.slug] : []),
		checks: runbook?.checks ?? [],
		// What's being changed. If somebody saves it first, this isn't saved over that.
		updatedAt: runbook?.updatedAt
	}));
	let saved: Runbook | undefined;
	const it = form(start, async (body) => {
		saved = runbook
			? await call(api.PUT('/api/v1/runbooks/{id}', { params: { path: { id: runbook.id } }, body }))
			: await call(api.POST('/api/v1/runbooks', { body }));
		toast.ok(`${saved.title} saved. ${saved.draft ? "It's still a draft." : 'The responder uses it from now on.'}`);
	});

	let view = $state<'write' | 'read'>('write');
	let ownSlug = $state(untrack(() => !!runbook));
	const components = $derived(shared.components.data ?? []);
</script>

<Form
	of={it}
	guard
	submit="Save runbook"
	blocked={!session.can('responder') && 'This needs the responder role'}
	ondone={() => saved && ondone(saved)}
	{oncancel}
>
	<Field name="title" label="Title" class="max-w-2xl">
		<Input
			bind:value={
				() => it.values.title,
				(next) => {
					it.values.title = String(next ?? '');
					if (!ownSlug) it.values.slug = slugify(it.values.title);
				}
			}
		/>
	</Field>

	<div class="xl:hidden">
		<Chips
			bind:value={view}
			label="Text or result"
			options={[
				{ value: 'write', label: 'Write' },
				{ value: 'read', label: 'Preview' }
			]}
		/>
	</div>
	<div class="grid grid-cols-1 gap-x-10 gap-y-5 xl:grid-cols-2">
		<Field
			name="body"
			label="Text"
			help="Write it as you'd tell a colleague at night. Markdown works: ## for headings, 1. for steps, `backticks` for commands."
			class={view === 'write' ? '' : 'max-xl:hidden'}
		>
			<Textarea mono rows={20} bind:value={it.values.body} />
		</Field>
		<section aria-label="Preview" class={['min-w-0', view === 'read' ? '' : 'max-xl:hidden']}>
			<p class="mb-1.5 font-semibold max-xl:hidden">Preview</p>
			<div class="border-t-2 border-line-strong pt-4">
				{#if it.values.body.trim()}<Markdown text={it.values.body} />{:else}<p class="text-ink-2">Nothing written yet.</p>{/if}
			</div>
		</section>
	</div>

	<Section
		title="When does the responder get it?"
		help="It gets the runbook with every incident that has one of these. People see it there too."
		class="mt-4"
	>
		<div class="grid grid-cols-1 gap-x-10 gap-y-6 xl:grid-cols-2">
			<div class="space-y-5">
				<Field name="components" label="Components" optional>
					<Picker
						multiple
						bind:value={it.values.components}
						options={components.map((c) => ({ value: c.slug, label: c.name, help: c.description }))}
					/>
				</Field>
				<Field
					name="checks"
					label="Checks with these names"
					optional
					help="For something that can break anywhere, such as disk*. Press Enter after each. * stands for anything."
				>
					<TagInput bind:value={it.values.checks} />
				</Field>
				<Field name="slug" label="Short name" help="Config files refer to it by this name.">
					<Input mono bind:value={it.values.slug} oninput={() => (ownSlug = true)} />
				</Field>
			</div>
			<div role="status">
				<p class="mb-2 font-semibold">Goes with</p>
				<Reach runbook={it.values} {components} {checks} />
			</div>
		</div>
	</Section>
</Form>
