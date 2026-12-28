<!--
  Suggested rules: the open ones in full, and what came of the others folded away. It stays on the page for as
  long as the page does, because the form for one is here. Somebody else may answer it while that's open, and what
  was written isn't lost then.
-->
<script lang="ts">
	import { api, ApiError, call, type SuggestedRule as Suggestion } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { resource } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Dialog, focusIfLost, Loadable, Notice, Section, toast } from '#lib/ui/index.ts';
	import AnsweredRule from './AnsweredRule.svelte';
	import RuleForm from './RuleForm.svelte';
	import { ruleBody, type RuleDraft } from './rules.ts';
	import SuggestedRule from './SuggestedRule.svelte';
	import { answeredLately, open, whereItGoes } from './suggestions.ts';

	interface Props {
		list: readonly Suggestion[];
		/** A heading of its own for the open ones, where nothing around it says what they are. */
		title?: string;
		help?: string;
		inIncident?: boolean;
		/** Loads the list again, and whatever else an answer changes. */
		onanswered: () => Promise<unknown>;
		/** What to read next after the last button is gone. */
		heading: () => HTMLElement | null | undefined;
	}
	let { list, title, help, inIncident = false, onanswered, heading }: Props = $props();

	const waiting = $derived(open(list));
	const over = $derived(answeredLately(list, slowClock.now));

	let editing = $state.raw<Suggestion>();
	/**
	 * What whoever has the form open was shown of it. The list may load a newer one behind it. Once the rules have
	 * changed meanwhile, that's what the server says about the form's own rule, and for which one.
	 */
	let seen = $state.raw<{ is: Suggestion; of?: string }>();
	function edit(suggestion: Suggestion) {
		editing = suggestion;
		seen = { is: suggestion };
	}
	async function look({ id }: Suggestion, rule: ReturnType<typeof ruleBody>) {
		const is = await call(api.POST('/api/v1/suggested-rules/{id}/preview', { params: { path: { id } }, body: rule }));
		if (editing?.id === id) seen = { is, of: JSON.stringify(rule) };
	}
	const tools = resource((signal) => (editing ? call(api.GET('/api/v1/tools', { signal })) : Promise.resolve(undefined)));

	async function save(draft: RuleDraft) {
		const from = editing!;
		const rule = ruleBody(draft);
		const body = { version: seen?.is.version ?? '', rule };
		let now: Suggestion;
		try {
			if (seen?.of && seen.of !== JSON.stringify(rule)) {
				await look(from, rule);
				throw new ApiError(409, 'You changed the rule again. Look at how it is now before you approve it.');
			}
			now = await call(api.POST('/api/v1/suggested-rules/{id}/approve', { params: { path: { id: from.id } }, body }));
		} catch (error) {
			if (!(error instanceof ApiError)) throw error;
			if (error.status === 409) await onanswered();
			if (editing !== from) {
				// The form that would say so is gone.
				toast.error(new ApiError(error.status, `“${draft.name}” wasn't added. ${error.message}`, {}, { cause: error }));
				return;
			}
			// The next try is about how it is now, so the form shows that.
			const fresh = error.status === 409 && list.find((it) => it.id === from.id)?.version;
			if (fresh && fresh !== seen?.is.version) await look(from, rule).catch(() => {}); // the first error says more
			throw error.withFields((path) => path.replace(/^rule\./, ''));
		}
		toast.ok(`“${now.rule.name}” added as rule ${now.rule.position + 1}.`);
		if (editing === from) editing = undefined;
		await answered();
	}
	async function answered() {
		await onanswered();
		focusIfLost(heading);
	}
</script>

{#snippet cards()}
	<div class="divide-y divide-line-strong border-y border-line-strong [&>*]:py-5">
		{#each waiting as suggestion (suggestion.id)}
			<SuggestedRule {suggestion} {inIncident} onchange={() => edit(suggestion)} onanswered={answered} />
		{/each}
	</div>
{/snippet}

{#if waiting.length || over.length}
	<div>
		{#if waiting.length}
			{#if title}<Section {title} {...help && { help }}>{@render cards()}</Section>
			{:else}{@render cards()}{/if}
		{/if}
		{#if over.length}
			<details class={waiting.length ? 'mt-3' : ''}>
				<summary class="py-1.5 font-medium">
					{waiting.length ? 'Answered lately' : 'Suggested rules that were answered lately'}
				</summary>
				<ul class="mt-1 divide-y divide-line border-y border-line">
					{#each over as suggestion (suggestion.id)}<li><AnsweredRule {suggestion} {inIncident} /></li>{/each}
				</ul>
			</details>
		{/if}
	</div>
{/if}

<Dialog
	bind:open={() => !!editing, (now) => !now && (editing = undefined)}
	title="Change “{visible(editing?.rule.name ?? '')}” first"
	size="wide"
>
	<Loadable from={tools}>
		{#snippet children(all)}
			<RuleForm rule={editing?.rule} tools={all ?? []} {save} submit="Approve rule" oncancel={() => (editing = undefined)}>
				{#if seen?.of && seen.is.place}
					<Notice tone="warn" live title="How it is now">
						<p class="wrap-anywhere">{visible(seen.is.place.problem || whereItGoes(seen.is.place))}</p>
						{#each seen.is.warnings as warning (warning)}<p class="mt-1.5 wrap-anywhere">{visible(warning)}</p>{/each}
					</Notice>
				{/if}
			</RuleForm>
		{/snippet}
	</Loadable>
</Dialog>
