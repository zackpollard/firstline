<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api, ApiError, call, type CheckRule } from '#lib/api/index.ts';
	import { loadChecks, loadSources } from '#lib/config/load.ts';
	import {
		afterSaving,
		emptyRule,
		previewRules,
		ruleBody,
		ruleValues,
		type Draft,
		type Outcome,
		type RuleValues
	} from '#lib/config/rules.ts';
	import RuleSentence from '#lib/config/RuleSentence.svelte';
	import { names, resource, shared } from '#lib/data/index.ts';
	import { listed, plural, spokenDuration, visible } from '#lib/format.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Empty,
		Form,
		form,
		Glyph,
		IconButton,
		Loadable,
		Managed,
		Menu,
		Notice,
		PageTitle,
		Section,
		Sheet,
		Skeleton,
		toast
	} from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';
	import RuleForm from './RuleForm.svelte';

	const rules = resource((signal) => call(api.GET('/api/v1/check-rules', { signal })), { on: ['settings.changed'] });
	const checks = loadChecks();
	const sources = loadSources();

	let nextKey = 0;
	const drafted = (rule: RuleValues & { id?: string }): Draft => ({ key: `rule-${nextKey++}`, ...rule });

	// Rules from config files always come first, and only the files can change them. The rest are made here.
	const fromFiles = $derived((rules.data ?? []).filter((rule) => rule.managed));
	const ours = (list: readonly CheckRule[]) => list.filter((rule) => !rule.managed);
	const asText = (list: readonly CheckRule[]) => JSON.stringify(ours(list).map((rule) => ({ id: rule.id, ...ruleValues(rule) })));

	/** The server's list that the one on the page was made from. Saving replaces it whole, so it has to be the same still. */
	let basedOn = $state.raw<string>();
	const onServer = $derived(rules.data && asText(rules.data));

	const it = form({ rules: [] as Draft[] }, async (values) => {
		const now = await call(api.GET('/api/v1/check-rules'));
		if (asText(now) !== basedOn) {
			rules.set(now);
			throw new ApiError(409, "Nothing was saved, because someone else changed the rules meanwhile. Look at what's above first.");
		}
		const count = preview.changes.length;
		const saved = await call(api.PUT('/api/v1/check-rules', { body: values.rules.map(ruleBody) }));
		toast.ok(count ? `Rules saved, and ${plural(count, 'check')} changed.` : 'Rules saved.');
		// The answer is the whole list, with the IDs of the new rules. What someone changed or opened on the page
		// meanwhile stays, as a change to what was just saved.
		it.values.rules = afterSaving($state.snapshot(it.values.rules), values.rules, ours(saved));
		values.rules = afterSaving(values.rules, values.rules, ours(saved));
		basedOn = asText(saved);
		rules.set(saved);
		// Someone else may have saved again before this answer got here, and their event has been and gone.
		void rules.refresh();
		void Promise.all([checks.refresh(), shared.components.refresh(), shared.overview.refresh()]);
	});

	function startOver() {
		it.reset({ rules: ours(rules.data ?? []).map((rule) => drafted({ id: rule.id, ...ruleValues(rule) })) });
		basedOn = onServer;
	}

	/** The rule in the open form, and where it goes in the list. */
	let editing = $state.raw<{ rule: RuleValues; at: number; isNew: boolean }>();

	// Follows the server until someone starts changing things here, an open form included.
	$effect(() => {
		if (onServer === undefined || onServer === basedOn || editing || it.dirty) return;
		untrack(startOver);
	});
	const theirs = $derived(ours(rules.data ?? []).length);
	const outdated = $derived(basedOn !== undefined && onServer !== basedOn && (it.dirty || !!editing));

	const mayEdit = $derived(session.can('admin') && basedOn !== undefined);
	/** Every rule in the order the server tries them. */
	const inOrder = $derived<RuleValues[]>([...fromFiles, ...it.values.rules]);
	const preview = $derived(previewRules(inOrder, checks.data ?? []));

	const withEdited = (rule: RuleValues) => {
		const { at, isNew } = editing!;
		const before = fromFiles.length;
		return { rules: inOrder.toSpliced(before + at, isNew ? 0 : 1, rule), at: before + at };
	};
	const add = (rule: RuleValues = emptyRule) => (editing = { rule, at: it.values.rules.length, isNew: true });

	// "Make a rule from it" on a check comes here with a source and a pattern.
	$effect(() => {
		const { searchParams } = page.url;
		if (!searchParams.size || !rules.data || !mayEdit) return;
		untrack(() => add({ ...emptyRule, sourceId: searchParams.get('source'), matchName: searchParams.get('name') ?? '' }));
		void goto(resolve('signals/rules'), { replace: true, shallow: true });
	});

	function move(at: number, by: -1 | 1) {
		const [rule] = it.values.rules.splice(at, 1);
		it.values.rules.splice(at + by, 0, rule!);
	}

	const outcome = (o: Outcome, plain: Outcome): string => {
		const said = [o.componentId ? names.component(o.componentId) : 'no component'];
		if (o.muted !== plain.muted) said.push(o.muted ? 'muted' : 'not muted');
		if (o.impact !== plain.impact) said.push(o.impact ? word('impact', o.impact).label.toLowerCase() : 'impact from its source');
		if (o.graceSeconds !== plain.graceSeconds)
			said.push(o.graceSeconds === null ? 'the usual wait' : `waits ${spokenDuration(o.graceSeconds)}`);
		return said.join(', ');
	};
</script>

<PageTitle title="Rules · Signals" />

{#snippet checkNames(list: readonly { id: string; name: string }[])}
	{#if list.length <= 5}{listed(
			list.map((c) => visible(c.name)),
			5
		)}{:else}{list
			.slice(0, 4)
			.map((c) => visible(c.name))
			.join(', ')} and {list.length - 4} more{/if}
{/snippet}

{#snippet about(i: number, rule: RuleValues)}
	{const result = $derived(preview.rules[i])}
	<span class="sign figures text-3xl leading-none">{i + 1}</span>
	<div class="min-w-0">
		<p class="max-w-prose"><RuleSentence {rule} sources={sources.data ?? []} /></p>
		{#if result && checks.data}
			<div class="mt-1 max-w-prose space-y-0.5 text-sm break-words text-ink-2">
				{#if result.takes.length}
					<p>Decides about {plural(result.takes.length, 'check')} now: {@render checkNames(result.takes)}.</p>
				{:else}<p>Decides about no check now.</p>{/if}
				{#if result.beaten.length}
					<p>Also matches {@render checkNames(result.beaten.map((b) => b.check))}, which a rule further up gets first.</p>
				{/if}
				{#if result.fixed.length}
					<p>
						Also matches {@render checkNames(result.fixed)}, which {result.fixed.length === 1
							? 'stays as it is'
							: 'stay as they are'}
						because someone edited {result.fixed.length === 1 ? 'it' : 'them'}.
					</p>
				{/if}
			</div>
		{/if}
	</div>
{/snippet}

{#snippet list()}
	<ol class="border-t border-line">
		{#each fromFiles as rule, i (rule.id)}
			<li
				class="grid grid-cols-[2.25rem_minmax(0,1fr)] gap-x-3 border-b border-line py-4 md:grid-cols-[2.75rem_minmax(0,1fr)_auto]"
			>
				{@render about(i, rule)}
				<div class="max-md:col-start-2 max-md:mt-1.5"><Managed /></div>
			</li>
		{/each}
		{#each it.values.rules as rule, i (rule.key)}
			{const number = $derived(fromFiles.length + i + 1)}
			<li
				class="grid grid-cols-[2.25rem_minmax(0,1fr)] gap-x-3 border-b border-line py-4 md:grid-cols-[2.75rem_minmax(0,1fr)_auto]"
			>
				{@render about(number - 1, rule)}
				{#if mayEdit}
					<div class="flex items-center gap-0.5 max-md:col-start-2 max-md:mt-2 max-md:-ml-2.5 md:self-start">
						<IconButton icon={ArrowUp} label="Move rule {number} up" disabled={i === 0} onclick={() => move(i, -1)} />
						<IconButton
							icon={ArrowDown}
							label="Move rule {number} down"
							disabled={i === it.values.rules.length - 1}
							onclick={() => move(i, 1)}
						/>
						<Menu
							label="More for rule {number}"
							items={[
								{ label: 'Edit', icon: Pencil, run: () => void (editing = { rule: $state.snapshot(rule), at: i, isNew: false }) },
								'line',
								{ label: 'Remove', icon: Trash2, danger: true, run: () => void it.values.rules.splice(i, 1) }
							]}
						/>
					</div>
				{/if}
			</li>
		{/each}
		<li class="grid grid-cols-[2.25rem_minmax(0,1fr)] gap-x-3 py-4 text-ink-2 md:grid-cols-[2.75rem_minmax(0,1fr)]">
			<Glyph shape="dash" class="mt-1.5" />
			<p class="max-w-prose">
				Checks that no rule matches have no component{#if preview.left.length}. Now that's {plural(preview.left.length, 'check')}:
					{preview.left
						.slice(0, 6)
						.map((c) => visible(c.name))
						.join(', ')}{preview.left.length > 6 ? ` and ${preview.left.length - 6} more` : ''}{/if}.
				{#if preview.left.length}<a href="{resolve('signals/checks')}?component=none" class="link whitespace-nowrap">
						Place them
					</a>{/if}
			</p>
		</li>
	</ol>
{/snippet}

<Section
	title="Rules"
	count={inOrder.length || undefined}
	help="They say where new checks belong, so nobody has to. The first rule that matches a check decides. Checks that someone edited by hand are left alone."
>
	{#snippet actions()}
		{#if mayEdit && inOrder.length}<Button look="primary" icon={Plus} onclick={() => add()}>Add a rule</Button>{/if}
	{/snippet}
	{#if fromFiles.length}
		<p class="mb-4 max-w-prose text-ink-2">
			The rules from your config files are tried first, and are changed in those files. {session.can('admin')
				? 'The ones you add here come after them.'
				: ''}
		</p>
	{/if}
	<Loadable from={rules}>
		{#snippet children()}
			{#if inOrder.length}
				{@render list()}
			{:else}
				<Empty title="No rules yet">
					A rule such as “checks named photos* belong to Photos” saves you from placing each check by hand.
					{#snippet actions()}
						{#if mayEdit}<Button look="primary" icon={Plus} onclick={() => add()}>Add a rule</Button>{/if}
					{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

{#if it.dirty}
	<Section title="Not saved yet" class="mt-10">
		{#if outdated}
			<Notice tone="warn" title="Someone else changed the rules meanwhile" class="mb-5">
				There {theirs === 1 ? 'is 1 rule' : `are ${theirs} rules`} made here on the server now. Saving yours would replace
				{theirs === 1 ? 'it' : 'them'}.
				{#snippet actions()}
					<Button size="small" onclick={startOver}>Show theirs and drop mine</Button>
					<Button size="small" onclick={() => void (basedOn = onServer)}>Keep mine</Button>
				{/snippet}
			</Notice>
		{/if}
		<Form of={it} guard submit="Save rules">
			{#snippet actions()}
				<Button look="quiet" onclick={startOver}>Discard changes</Button>
			{/snippet}
			{#if !checks.data}<Skeleton rows={2} />
			{:else if preview.changes.length}
				<div>
					<p class="mb-3">Saving changes {plural(preview.changes.length, 'check')} at once:</p>
					<ul class="border-t border-line">
						{#each preview.changes.slice(0, 100) as { check, before, after } (check.id)}
							<li class="grid gap-x-6 border-b border-line py-2.5 md:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
								<span class="font-semibold break-words">{visible(check.name)}</span>
								<span class="flex flex-wrap items-center gap-x-2">
									<span class="text-ink-2">{outcome(before, after)}</span>
									<ArrowRight class="size-4 shrink-0 text-ink-2" aria-label="becomes" />
									<span>{outcome(after, before)}</span>
								</span>
							</li>
						{/each}
					</ul>
					{#if preview.changes.length > 100}<p class="mt-2 text-ink-2">And {preview.changes.length - 100} more.</p>{/if}
				</div>
			{:else}<p>No check changes now. The rules are for checks that turn up later.</p>{/if}
		</Form>
	</Section>
{/if}

<Sheet
	bind:open={() => !!editing, (open) => !open && (editing = undefined)}
	title={editing?.isNew ? 'Add a rule' : `Edit rule ${fromFiles.length + (editing?.at ?? 0) + 1}`}
>
	{#if editing}
		{const { rule, at, isNew } = $derived(editing)}
		<RuleForm
			{rule}
			others={withEdited}
			checks={checks.data ?? []}
			sources={sources.data ?? []}
			submit={isNew ? 'Add to the list' : 'Change it in the list'}
			ondone={(values) => {
				it.values.rules.splice(at, isNew ? 0 : 1, isNew ? drafted(values) : { ...it.values.rules[at]!, ...values });
				editing = undefined;
			}}
			oncancel={() => (editing = undefined)}
		/>
	{/if}
</Sheet>
