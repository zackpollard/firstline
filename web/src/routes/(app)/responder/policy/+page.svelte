<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import CopyPlus from '@lucide/svelte/icons/copy-plus';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { api, ApiError, call, type PolicyRule } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { inTurn } from '#lib/people/in-turn.ts';
	import { moved, neverReached, ruleBody, toDraft, type RuleDraft } from '#lib/people/rules.ts';
	import RuleText from '#lib/people/RuleText.svelte';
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
		Section,
		Status,
		Switch,
		toast
	} from '#lib/ui/index.ts';
	import RuleForm from './RuleForm.svelte';
	import Tester from './Tester.svelte';

	const rules = resource((signal) => call(api.GET('/api/v1/policy/rules', { signal })), { on: ['settings.changed'] });
	const tools = resource((signal) => call(api.GET('/api/v1/tools', { signal })), { on: ['settings.changed', 'runner.changed'] });

	const admin = $derived(session.can('admin'));
	let decided = $state<string>();

	const latest = () => call(api.GET('/api/v1/policy/rules'));
	const saved = inTurn<RuleDraft>({
		load: latest,
		save: async (list) => rules.set(await call(api.PUT('/api/v1/policy/rules', { body: list.map(ruleBody) })))
	});
	const gone = () => new ApiError(409, 'Someone deleted this rule in the meantime.');
	const changed = () =>
		new ApiError(409, 'Someone changed this rule in the meantime. Close this and open it again to see how it is now.');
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
		const place = (rules.data ?? []).findIndex((r) => r.id === rule.id) + 1;
		toast.ok(`“${rule.name}” is rule ${place} now.`, { label: 'Undo', run: () => void undo(shift(rule.id, -by)) });
	}
	async function undo(work: Promise<void>) {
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
	const remove = (rule: PolicyRule) =>
		confirm({
			title: `Delete the rule “${rule.name}”?`,
			body: 'The rules below it decide instead, from the next action on. To keep it for later, turn it off.',
			action: 'Delete rule',
			danger: true,
			run: async () => {
				let place = -1;
				await saved.change((list) => {
					place = list.findIndex((r) => r.id === rule.id);
					if (place < 0) throw gone();
					if (!same(list[place]!, rule)) throw changed();
					return list.toSpliced(place, 1);
				});
				const back = () => saved.change((list) => list.toSpliced(place, 0, rule));
				toast.ok(`“${rule.name}” deleted.`, { label: 'Undo', run: () => void undo(back()) });
			}
		});

	let dialog = $state(false);
	let editing = $state.raw<RuleDraft>();
	/** The rule a new one goes below. Without one it goes on top, where it's sure to be reached. */
	let below = $state<string>();
	function edit(rule: RuleDraft | undefined, after?: string) {
		editing = rule;
		below = after;
		dialog = true;
	}
	async function save(rule: RuleDraft) {
		const opened = editing?.id ? editing : undefined;
		let index = 0;
		const place = (list: RuleDraft[]) => {
			if (!opened) {
				index = list.findIndex((r) => r.id === below) + 1;
				return list.toSpliced(index, 0, rule);
			}
			index = list.findIndex((r) => r.id === opened.id);
			if (index < 0) throw gone();
			if (!same(list[index]!, opened)) throw changed();
			return list.with(index, rule);
		};
		try {
			await saved.change(place);
		} catch (error) {
			if (!(error instanceof ApiError)) throw error;
			// The whole list is sent, so its errors name this rule by its place.
			const mine = `[${index}].`;
			const named = Object.entries(error.fields).map(([path, text]) => [
				path.startsWith(mine) ? path.slice(mine.length) : path,
				text
			]);
			throw new ApiError(error.status, error.message, Object.fromEntries(named), { cause: error });
		}
		toast.ok(opened ? `“${rule.name}” saved.` : `“${rule.name}” added as rule ${index + 1}.`);
	}
</script>

<PageTitle title="Policy · Responder" />
<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem]">
	<Section
		title="Rules"
		help="For every action it wants to take, the first rule that fits decides. So the order matters: put exceptions above."
	>
		{#snippet actions()}
			{#if admin && rules.data && !rules.data.some((r) => r.managed)}
				<Button look="primary" icon={Plus} onclick={() => edit(undefined)}>Add a rule</Button>
			{/if}
		{/snippet}
		<Loadable from={rules}>
			{#snippet children(all)}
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
									{#if tools.data && neverReached(all, i, tools.data)}
										<p class="mt-1.5 flex max-w-prose gap-1.5 text-sm text-warn-text">
											<Glyph shape="warn" class="mt-[0.2em] text-warn" />
											Nothing gets this far now: a rule above decides first about every tool this is for. Move it up to use it.
										</p>
									{/if}
								</div>
								{#if editable}
									<div class="flex items-center gap-0.5 max-sm:col-start-2 max-sm:mt-2 max-sm:-ml-2.5 sm:self-start">
										<IconButton icon={ArrowUp} label="Move “{rule.name}” up" disabled={i === 0} onclick={() => move(rule, -1)} />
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
										<Switch bare class="ml-2" label="Use “{rule.name}”" checked={rule.enabled} onchange={(on) => use(rule, on)} />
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
						Without rules it may look at things and keep records, and it asks a person before anything else. Add a rule to let it
						do more by itself, or to forbid something.
					</Empty>
				{/if}
				<Dialog bind:open={dialog} title={editing?.id ? `Edit “${editing.name}”` : 'Add a rule'} size="wide">
					<RuleForm rule={editing} tools={tools.data ?? []} {save} onclose={() => (dialog = false)} />
				</Dialog>
			{/snippet}
		</Loadable>
	</Section>

	<div class="lg:sticky lg:top-6 lg:self-start">
		<Loadable from={tools} rows={3}>
			{#snippet children(all)}
				<Tester tools={all} rules={rules.data ?? []} ondecided={(id) => (decided = id)} />
			{/snippet}
		</Loadable>
	</div>
</div>
