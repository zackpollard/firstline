<!-- What the responder wrote down about this component from its own incidents. People have the last word on it. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, ApiError, call, type Experience, type Runbook } from '#lib/api/index.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Checkbox, Field, Form, form, Input, Notice, Section, Textarea, Time, toast } from '#lib/ui/index.ts';

	interface Props {
		/** Newest first. */
		versions: Experience[];
		id: string;
		runbooks: Runbook[];
		refresh: () => Promise<unknown>;
	}
	let { versions, id, runbooks, refresh }: Props = $props();
	const uid = $props.id();
	const book = $derived(versions[0]);
	/** The version someone is editing. */
	let editing = $state<number>();

	const edit = form(
		{ lines: [] as { was: string; text: string; pinned: boolean; removed: boolean }[], reason: '' },
		async ({ lines, reason }) => {
			const kept = lines.filter((line) => !line.removed).map(({ was, text, pinned }) => ({ was, text, pinned }));
			try {
				await call(
					api.PUT('/api/v1/components/{id}/experience', {
						params: { path: { id } },
						body: { version: editing!, lines: kept, reason }
					})
				);
			} catch (error) {
				if (error instanceof ApiError && error.status === 409) await refresh();
				throw error;
			}
			await refresh();
		}
	);
	function start(from: Experience) {
		edit.reset({ lines: from.lines.map(({ text, pinned }) => ({ was: text, text, pinned, removed: false })), reason: '' });
		editing = from.version;
	}

	async function accept(runbook: Runbook, line: string) {
		try {
			await call(
				api.POST('/api/v1/components/{id}/experience/accept', {
					params: { path: { id } },
					body: { runbookId: runbook.id, line }
				})
			);
			toast.ok(`Added to ${runbook.title}.`);
		} finally {
			await refresh();
		}
	}
	/** A chat links here, and by the time this has loaded the browser has given up on looking for it. */
	function arrive(node: HTMLElement) {
		if (location.hash === '#learned') node.closest('section')?.scrollIntoView({ block: 'start' });
	}
	const isNew = (added: string) => Date.now() - Date.parse(added) < 7 * 86_400_000;
</script>

{#if book}
	<!-- The margin keeps it clear of the bar that says what needs someone. -->
	<Section title="Responder’s runbook" class="scroll-mt-24">
		<p class="text-sm text-ink-2" {@attach arrive}>
			Version {book.version} · <Time at={book.at} /> · Experience only. Your runbooks take priority.
		</p>
		{#if editing}
			{#if editing !== book.version}
				<Notice tone="warn" live class="mt-3">
					Version {book.version} was saved while you were editing version {editing}. Cancel and start again from the new one.
				</Notice>
			{/if}
			<Form of={edit} submit="Save" class="mt-4" oncancel={() => (editing = undefined)} ondone={() => (editing = undefined)}>
				{#each edit.values.lines as line, i (line.was)}
					<div class="border-b border-line pb-4">
						{#if line.removed}
							<p class="wrap-anywhere text-ink-2">Removed · <del>{line.was}</del></p>
						{:else}
							{const place = $derived(edit.values.lines.slice(0, i).filter((l) => !l.removed).length)}
							<Field name="lines[{place}].text" label="Line {i + 1}"><Textarea bind:value={line.text} rows={2} /></Field>
							<Checkbox bind:checked={line.pinned} label="Pin line {i + 1}" class="mt-2" />
						{/if}
						<Button size="small" look="quiet" class="mt-2" onclick={() => void (line.removed = !line.removed)}>
							{line.removed ? 'Keep' : 'Remove'} line {i + 1}
						</Button>
					</div>
				{/each}
				<Field name="reason" label="Why" optional help="Needed when you change or remove a line. The responder reads it.">
					<Input bind:value={edit.values.reason} />
				</Field>
			</Form>
		{:else}
			{#each book.lines as line, i (line.text)}
				<p id="{uid}-{i}" class="my-3 wrap-anywhere">
					{#if line.pinned}<strong class="mr-1">Pinned ·</strong>{/if}{#if isNew(line.added)}<strong class="mr-1">
							New ·
						</strong>{/if}{line.text}
					<a class="link" href={resolve(`incidents/${line.number}`)}>#{line.number}</a>
				</p>
				{#each runbooks.filter((r) => !r.managed && !r.body.includes(line.text)) as runbook (runbook.id)}
					<Button
						needs="responder"
						size="small"
						class="mr-2 mb-2"
						aria-describedby="{uid}-{i}"
						onclick={() => accept(runbook, line.text)}
					>
						<span class="text-left wrap-anywhere whitespace-normal">Add to {runbook.title}</span>
					</Button>
				{/each}
			{:else}
				<p class="my-3 text-ink-2">Nothing in it now.</p>
			{/each}
			{#if book.lines.length && session.can('responder')}
				<div class="mt-3"><Button size="small" onclick={() => start(book)}>Edit or pin lines</Button></div>
			{/if}
		{/if}
		<details class="mt-4">
			<summary class="cursor-pointer">Version history</summary>
			{#each versions as v, i (v.version)}
				{const old = $derived(versions[i + 1]?.lines ?? [])}
				<div class="mt-3 wrap-anywhere">
					<strong>Version {v.version}</strong> · <Time at={v.at} />
					{#each old.filter((l) => !v.lines.some((x) => x.text === l.text)) as l (l.text)}
						<p>Removed · <del>{l.text}</del></p>
					{/each}
					{#each v.lines.filter((l) => !old.some((x) => x.text === l.text && x.pinned === l.pinned)) as l (l.text)}
						<p>
							{l.pinned ? 'Pinned' : old.some((x) => x.text === l.text) ? 'Unpinned' : 'Added'} · {l.text}
							<a class="link" href={resolve(`incidents/${l.number}`)}>#{l.number}</a>
						</p>
					{/each}
					{#if v.by.kind === 'user' && v.reason}<p>{v.reason}</p>{/if}
				</div>
			{/each}
		</details>
	</Section>
{/if}
