<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import CopyPlus from '@lucide/svelte/icons/copy-plus';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, ApiError, call, versioned, type PolicyRule, type SuggestedRule } from '#lib/api/index.ts';
	import { ListChanged, names, resource, ruleList, shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { moved, neverReached, plain, ruleBody, ruleSentence, toDraft, type RuleDraft } from '#lib/people/rules.ts';
	import RuleForm from '#lib/people/RuleForm.svelte';
	import RuleText from '#lib/people/RuleText.svelte';
	import SuggestedRules from '#lib/people/SuggestedRules.svelte';
	import { day, open } from '#lib/people/suggestions.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Dialog,
		Empty,
		Glyph,
		IconButton,
		Loadable,
		Managed,
		Menu,
		PageTitle,
		Problem,
		Section,
		Status,
		Switch,
		toast
	} from '#lib/ui/index.ts';
	import Tester from './Tester.svelte';

	const rules = resource((signal) => versioned(api.GET('/api/v1/policy/rules', { signal })), { on: ['settings.changed'] });
	const tools = resource((signal) => call(api.GET('/api/v1/tools', { signal })), { on: ['settings.changed', 'runner.changed'] });
	const suggested = resource((signal) => call(api.GET('/api/v1/suggested-rules', { signal })), {
		on: ['toolcall.changed', 'settings.changed'],
		every: 2_000
	});
	/** Then the button that matters most is one of theirs. */
	const waiting = $derived(open(suggested.data ?? []).length > 0);
	/** Where a rule came from, if it was suggested. */
	const origins = $derived(new Map((suggested.data ?? []).flatMap((it) => (it.ruleId ? [[it.ruleId, it] as const] : []))));

	const admin = $derived(session.can('admin'));
	let decided = $state<string>();

	const saved = ruleList<PolicyRule, RuleDraft>(rules, (list, header) =>
		versioned(api.PUT('/api/v1/policy/rules', { params: { header }, body: list.map(ruleBody) }))
	);
	const gone = () => new ApiError(409, 'Someone deleted this rule in the meantime.');
	const same = (a: RuleDraft, b: RuleDraft) => JSON.stringify(toDraft(a)) === JSON.stringify(toDraft(b));

	/** Moves a rule by a number of places, wherever it is by then. */
	const shift = (id: string, by: number) =>
		saved.change((list) => {
			const index = list.findIndex((r) => r.id === id);
			if (index < 0) throw gone();
			return moved(list, index, by);
		});
	async function move(rule: PolicyRule, by: number) {
		await shift(rule.id, by);
		const place = (rules.data?.list ?? []).findIndex((r) => r.id === rule.id) + 1;
		toast.ok(`“${rule.name}” is rule ${place} now.`, { label: 'Undo', run: () => void undo(shift(rule.id, -by)) });
	}
	async function undo(work: Promise<unknown>) {
		try {
			await work;
			toast.ok('Put back.');
		} catch (error) {
			toast.error(error);
		}
	}
	async function use(rule: PolicyRule, enabled: boolean) {
		await saved.change((list) => {
			if (!list.some((r) => r.id === rule.id)) throw gone();
			return list.map((r) => (r.id === rule.id ? { ...r, enabled } : r));
		});
		toast.ok(enabled ? `“${rule.name}” counts again.` : `“${rule.name}” is off. The rules below it decide instead.`);
	}
	const remove = (rule: PolicyRule) => {
		const based = saved.begin();
		return confirm({
			title: `Delete the rule “${rule.name}”?`,
			body: 'The rules below it decide instead, from the next action on. To keep it for later, turn it off.',
			action: 'Delete rule',
			danger: true,
			run: async () => {
				let place = -1;
				let removed: RuleDraft = rule;
				await based((list) => {
					place = list.findIndex((r) => r.id === rule.id);
					if (place < 0) throw gone();
					// The question was about the rule as it was then.
					if (!same(list[place]!, rule))
						throw new ApiError(409, 'Someone changed this rule meanwhile. Close this and look at it before you delete it.');
					removed = list[place]!;
					return list.toSpliced(place, 1);
				});
				const back = () => saved.change((list): RuleDraft[] => (list as RuleDraft[]).toSpliced(place, 0, removed));
				toast.ok(`“${rule.name}” deleted.`, { label: 'Undo', run: () => void undo(back()) });
			}
		});
	};

	interface Editor {
		rule: RuleDraft | undefined;
		/** The rule a new one goes below. Without one it goes on top, where it's sure to be reached. */
		below?: string | undefined;
		/** Saves what's in the form, based on the list as it was when the form was opened. */
		commit: ReturnType<typeof saved.begin>;
	}
	/**
	 * The open form. Someone may close it while it's saving and open another, so what a save comes back with only
	 * touches the one it was sent from.
	 */
	let editor = $state.raw<Editor>();
	const edit = (rule: RuleDraft | undefined, below?: string) => (editor = { rule, below, commit: saved.begin() });

	async function save({ id: _, ...rule }: RuleDraft) {
		const from = editor!;
		const opened = from.rule?.id ? from.rule : undefined;
		let index = 0;
		const place = (list: RuleDraft[]): RuleDraft[] => {
			if (!opened) {
				index = list.findIndex((r) => r.id === from.below) + 1;
				return list.toSpliced(index, 0, rule);
			}
			index = list.findIndex((r) => r.id === opened.id);
			if (index < 0) throw gone();
			// Whether it counts isn't in the form, so that stays as somebody else may have left it.
			return list.with(index, { ...rule, id: opened.id!, enabled: list[index]!.enabled });
		};
		try {
			await from.commit(place);
		} catch (error) {
			if (!(error instanceof ApiError)) throw error;
			if (editor !== from) {
				// The form that would say so is gone.
				toast.error(new ApiError(error.status, `“${rule.name}” wasn't saved. ${error.message}`, {}, { cause: error }));
				return;
			}
			if (opened && error.status === 409) throw overtaken(from, opened, error);
			// The whole list is sent, so its errors name this rule by its place.
			const mine = `[${index}].`;
			throw error.withFields((path) => (path.startsWith(mine) ? path.slice(mine.length) : path));
		}
		toast.ok(opened ? `“${rule.name}” saved.` : `“${rule.name}” added as rule ${index + 1}.`);
		if (editor === from) editor = undefined;
	}
	/** Somebody was faster. What was written stays in the form, and this says what saving it now would do. */
	function overtaken(from: Editor, opened: RuleDraft, error: ApiError): ApiError {
		const say = (text: string) => new ApiError(409, text, {}, { cause: error });
		const theirs = rules.data?.list.find((r) => r.id === opened.id);
		if (!theirs) {
			// Without its ID this is the form for a new rule, with everything that's in it.
			editor = { rule: { ...opened, id: undefined }, commit: from.commit };
			return say('Someone deleted this rule meanwhile. What you wrote is still here: add it as a new rule, or cancel.');
		}
		if (!(error instanceof ListChanged)) return error;
		if (same({ ...theirs, enabled: opened.enabled }, opened))
			return say('Someone else changed the rules meanwhile, so nothing was saved yet. Save again to put yours among them.');
		const name = (slug: string) => shared.components.data?.find((c) => c.slug === slug)?.name ?? slug;
		const now = [
			`Now it says: “${plain(ruleSentence(theirs, name))}”`,
			...(theirs.name !== opened.name ? [`It's called “${theirs.name}”.`] : []),
			...(theirs.reason !== opened.reason
				? [theirs.reason ? `The reason is: “${theirs.reason}”` : 'It has no reason any more.']
				: [])
		].join(' ');
		return say(
			`Someone else changed this rule meanwhile, so nothing was saved yet. ${now} Save again to replace that with yours.`
		);
	}
</script>

{#snippet origin(from: SuggestedRule)}
	<p class="mt-1 text-sm text-ink-2">
		Suggested {#if from.client}by “{visible(from.client)}”{' '}{/if}in
		<a href={resolve(`incidents/${from.incidentNumber}`)} class="link figures">#{from.incidentNumber}</a>,
		{from.edited ? 'changed and approved' : 'approved'} by {names.user(from.decidedBy ?? '')}{from.decidedAt
			? ` on ${day(from.decidedAt)}`
			: ''}{from.ruleNow === 'changed' ? ', and changed since' : ''}.
	</p>
{/snippet}

<PageTitle title="Policy · Responder" />
<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
	<div class="min-w-0 space-y-10">
		{#if suggested.error && !suggested.data}<Problem error={suggested.error} retry={() => suggested.refresh()} />{/if}
		<SuggestedRules
			title="Suggested rules"
			help="What could run without asking next time."
			list={suggested.data ?? []}
			heading={() => document.querySelector('h1')}
			onanswered={() => Promise.all([suggested.refresh(), rules.refresh(), shared.waiting.refresh()])}
		/>
		<Section
			title="Rules"
			help="For every action it wants to take, the first rule that fits decides. So the order matters: put exceptions above."
		>
			{#snippet actions()}
				{#if admin && rules.data && !rules.data.list.some((r) => r.managed)}
					<Button look={waiting ? 'plain' : 'primary'} icon={Plus} onclick={() => edit(undefined)}>Add a rule</Button>
				{/if}
			{/snippet}
			<Loadable from={rules}>
				{#snippet children({ list: all })}
					{const managed = $derived(all.some((r) => r.managed))}
					{const editable = $derived(admin && !managed)}
					{#if managed}<div class="mb-4"><Managed look="notice" /></div>{/if}
					{#if all.length}
						<ol class="border-t border-line">
							{#each all as rule, i (rule.id)}
								<li
									class={[
										'grid grid-cols-[2.25rem_1fr] gap-x-3 border-b border-line py-4 transition-colors sm:grid-cols-[2.75rem_1fr_auto]',
										decided === rule.id && '-mx-3 bg-surface px-3'
									]}
								>
									<span class={['sign figures text-3xl leading-none', rule.enabled ? 'text-ink' : 'text-ink-3']}>{i + 1}</span>
									<div class={['min-w-0', !rule.enabled && 'text-ink-3']}>
										<p class="flex flex-wrap items-center gap-x-3 gap-y-1">
											<Status group="effect" value={rule.effect} />
											<span class="font-semibold">{rule.name}</span>
											{#if !rule.enabled}<span class="rounded-sm bg-sunken px-1.5 py-0.5 text-sm text-ink-2">Off</span>{/if}
											{#if decided === rule.id}<span class="text-sm font-semibold">This one decides</span>{/if}
										</p>
										<p class="mt-1 max-w-prose"><RuleText {rule} /></p>
										{#if rule.reason}<p class="mt-1 max-w-prose text-sm text-ink-2">Why: {rule.reason}</p>{/if}
										{#if origins.has(rule.id)}{@render origin(origins.get(rule.id)!)}{/if}
										{#if tools.data && neverReached(all, i, tools.data)}
											<p class="mt-1.5 flex max-w-prose gap-1.5 text-sm text-warn-text">
												<Glyph shape="warn" class="mt-[0.2em] text-warn" />
												Nothing gets this far now: a rule above decides first about every tool this is for. Move it up to use it.
											</p>
										{/if}
									</div>
									{#if editable}
										<div class="flex items-center gap-0.5 max-sm:col-start-2 max-sm:mt-2 max-sm:-ml-2.5 sm:self-start">
											<IconButton
												icon={ArrowUp}
												label="Move “{rule.name}” up"
												disabled={i === 0}
												onclick={() => move(rule, -1)}
											/>
											<IconButton
												icon={ArrowDown}
												label="Move “{rule.name}” down"
												disabled={i === all.length - 1}
												onclick={() => move(rule, 1)}
											/>
											<Menu
												label="More for “{rule.name}”"
												items={[
													{ label: 'Edit', icon: Pencil, run: () => edit(rule) },
													{
														label: 'Copy to a new rule',
														icon: CopyPlus,
														run: () => {
															const { id: _, ...copy } = rule;
															edit({ ...copy, name: `${rule.name} (copy)` }, rule.id);
														}
													},
													'line',
													{ label: 'Delete', icon: Trash2, danger: true, run: () => remove(rule) }
												]}
											/>
											<Switch
												bare
												class="ml-2"
												label="Use “{rule.name}”"
												checked={rule.enabled}
												onchange={(on) => use(rule, on)}
											/>
										</div>
									{/if}
								</li>
							{/each}
							<li class="grid grid-cols-[2.25rem_1fr] gap-x-3 py-4 text-ink-2 sm:grid-cols-[2.75rem_1fr]">
								<Glyph shape="dash" class="mt-1.5" />
								<p class="max-w-prose">If no rule fits, it may look at things and keep records, and asks before anything else.</p>
							</li>
						</ol>
					{:else}
						<Empty title="No rules">
							Without rules it may look at things and keep records, and it asks a person before anything else. Add a rule to let
							it do more by itself, or to forbid something.
						</Empty>
					{/if}
					<Dialog
						bind:open={() => !!editor, (open) => !open && (editor = undefined)}
						title={editor?.rule?.id ? `Edit “${editor.rule.name}”` : 'Add a rule'}
						size="wide"
					>
						<RuleForm rule={editor?.rule} tools={tools.data ?? []} {save} oncancel={() => (editor = undefined)} />
					</Dialog>
				{/snippet}
			</Loadable>
		</Section>
	</div>

	<div class="lg:sticky lg:top-6 lg:self-start">
		<Loadable from={tools} rows={3}>
			{#snippet children(all)}
				<!-- An answer counts for the rules on screen, so there's nothing to ask before they are. -->
				{#if rules.data}<Tester tools={all} rules={rules.data.list} ondecided={(id) => (decided = id)} />{/if}
			{/snippet}
		</Loadable>
	</div>
</div>
