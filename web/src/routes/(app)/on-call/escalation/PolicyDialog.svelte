<!-- Adds an escalation policy or changes one, step by step. -->
<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import Plus from '@lucide/svelte/icons/plus';
	import X from '@lucide/svelte/icons/x';
	import { untrack } from 'svelte';
	import { api, call, type EscalationPolicy, type PageTarget, type Rota } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { slugify, spokenDuration } from '#lib/format.ts';
	import { moved } from '#lib/people/rules.ts';
	import { Button, Checkbox, Dialog, Field, Form, form, IconButton, Input, invalid, Picker, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		policy?: EscalationPolicy | undefined;
		rotas: readonly Rota[];
		/** There's no default yet, so a new one is likely meant to be it. */
		first: boolean;
		onsaved: () => Promise<unknown>;
	}
	let { open = $bindable(), policy, rotas, first, onsaved }: Props = $props();

	interface Step {
		key: number;
		/** As "rota:id" and "user:id", which is what the picker can hold. */
		targets: string[];
		waitMinutes: number | null;
	}
	let keys = 0;
	const step = (targets: string[] = [], waitMinutes: number | null = 10): Step => ({ key: ++keys, targets, waitMinutes });
	let named = $state(false);

	const draft = form(
		{ name: '', slug: '', isDefault: false, repeat: 2 as number | null, steps: [step()] },
		async ({ name, slug, isDefault, repeat, steps }) => {
			// The server has one message for all steps. These say which one it is.
			steps.forEach((s, i) => {
				if (!s.targets.length) throw invalid(`steps[${i}].targets`, 'Choose at least one person or rota.');
				if (!s.waitMinutes || s.waitMinutes < 1) throw invalid(`steps[${i}].waitMinutes`, 'Enter 1 or more.');
			});
			const body = {
				...{ name, slug, isDefault, repeat: repeat as number },
				steps: steps.map((s) => ({
					waitMinutes: s.waitMinutes as number,
					targets: s.targets.map((target) => {
						const [kind, id] = target.split(':');
						return { kind: kind as PageTarget['kind'], id: id! };
					})
				}))
			};
			if (policy) await call(api.PUT('/api/v1/escalation/{id}', { params: { path: { id: policy.id } }, body }));
			else await call(api.POST('/api/v1/escalation', { body }));
			await onsaved();
			toast.ok(`${name} ${policy ? 'saved' : 'added'}.`);
		}
	);

	$effect(() => {
		if (!open) return;
		named = !!policy;
		const at = policy;
		untrack(() =>
			draft.reset({
				...{ name: at?.name ?? '', slug: at?.slug ?? '', isDefault: at?.isDefault ?? first, repeat: at?.repeat ?? 2 },
				steps: at?.steps.map((s) =>
					step(
						s.targets.map((t) => `${t.kind}:${t.id}`),
						s.waitMinutes
					)
				) ?? [step()]
			})
		);
	});

	function move(index: number, by: number) {
		draft.values.steps = moved(draft.values.steps, index, by);
	}

	const choices = $derived([
		...rotas.map((r) => ({ value: `rota:${r.id}`, label: r.name, help: 'Rota: whoever is on call' })),
		...(shared.users.data ?? []).filter((u) => !u.disabled).map((u) => ({ value: `user:${u.id}`, label: u.name }))
	]);
	const total = $derived(draft.values.steps.reduce((sum, s) => sum + (s.waitMinutes ?? 0), 0) * (draft.values.repeat ?? 1));
</script>

<Dialog bind:open title={policy ? `Edit ${policy.name}` : 'Add an escalation policy'} size="wide">
	<Form of={draft} submit={policy ? 'Save policy' : 'Add policy'} ondone={() => (open = false)} oncancel={() => (open = false)}>
		<div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
			<Field name="name" label="Name">
				<Input
					bind:value={
						() => draft.values.name,
						(name) => {
							draft.values.name = String(name ?? '');
							if (!named) draft.values.slug = slugify(draft.values.name);
						}
					}
				/>
			</Field>
			<Field name="slug" label="Short name" help="Config files refer to the policy by this.">
				<Input
					mono
					bind:value={
						() => draft.values.slug,
						(slug) => {
							draft.values.slug = String(slug ?? '');
							named = true;
						}
					}
				/>
			</Field>
		</div>

		<Field name="steps" label="Steps" group help="Everybody in a step is told at the same time, on all their channels.">
			<ol class="divide-y divide-line border-y border-line">
				{#each draft.values.steps as s, i (s.key)}
					<li class="grid grid-cols-[2rem_1fr] gap-x-3 py-4">
						<span class="sign figures pt-5 text-3xl text-ink-3">{i + 1}</span>
						<div class="flex min-w-0 flex-col gap-4 sm:flex-row sm:items-start">
							<Field name="steps[{i}].targets" label="Tell" class="flex-1">
								<Picker multiple bind:value={s.targets} options={choices} placeholder="A person or a rota" />
							</Field>
							<Field name="steps[{i}].waitMinutes" label="Then wait" class="sm:w-36">
								<div class="flex items-center gap-2">
									<Input type="number" min="1" bind:value={s.waitMinutes} class="figures w-20!" /><span>min</span>
								</div>
							</Field>
							<div class="flex sm:pt-7">
								<IconButton icon={ArrowUp} label="Move step {i + 1} up" disabled={i === 0} onclick={() => move(i, -1)} />
								<IconButton
									icon={ArrowDown}
									label="Move step {i + 1} down"
									disabled={i === draft.values.steps.length - 1}
									onclick={() => move(i, 1)}
								/>
								<IconButton
									icon={X}
									label="Remove step {i + 1}"
									disabled={draft.values.steps.length === 1}
									onclick={() => void draft.values.steps.splice(i, 1)}
								/>
							</div>
						</div>
					</li>
				{/each}
			</ol>
			<div class="mt-3">
				<Button
					size="small"
					icon={Plus}
					disabled={draft.values.steps.length >= 10}
					onclick={() => void draft.values.steps.push(step())}
				>
					Add a step
				</Button>
			</div>
		</Field>

		<Field name="repeat" label="Go through the steps">
			<div class="flex items-center gap-2">
				<Input type="number" min="1" max="10" bind:value={draft.values.repeat} class="figures w-20!" />
				<span>{draft.values.repeat === 1 ? 'time' : 'times'}</span>
			</div>
		</Field>
		{#if total > 0}
			<p class="-mt-2 text-ink-2">
				If nobody acknowledges, it stops after {spokenDuration(total * 60)}. While the incident stays open, a new page goes out 30
				minutes later.
			</p>
		{/if}
		<Checkbox
			bind:checked={draft.values.isDefault}
			label="Make this the default"
			help="For pages about any component that has no policy of its own. There's one default, so it takes over from the one there is now."
		/>
	</Form>
</Dialog>
