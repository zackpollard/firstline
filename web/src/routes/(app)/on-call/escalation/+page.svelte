<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, call, type EscalationPolicy, type OnCall, type PageTarget } from '#lib/api/index.ts';
	import { plural, spokenDuration } from '#lib/format.ts';
	import { roundMinutes } from '#lib/people/ladder.ts';
	import { onCall } from '#lib/people/on-call.svelte.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Empty,
		Glyph,
		Loadable,
		Managed,
		Menu,
		Notice,
		PageTitle,
		Person,
		Section,
		toast
	} from '#lib/ui/index.ts';
	import PolicyDialog from './PolicyDialog.svelte';

	const oncall = onCall();
	let editing = $state.raw<EscalationPolicy>();
	let dialog = $state(false);
	function edit(policy: EscalationPolicy | undefined) {
		editing = policy;
		dialog = true;
	}

	const sorted = (data: OnCall) => data.policies.toSorted((a, b) => Number(b.isDefault) - Number(a.isDefault));
	const rotaOf = (data: OnCall, target: PageTarget) => data.rotas.find((r) => r.id === target.id);

	const makeDefault = (policy: EscalationPolicy) =>
		confirm({
			title: `Use “${policy.name}” for pages?`,
			body: 'Every new page goes through it from now on. Pages that are already out keep the policy they started with.',
			action: 'Use this policy',
			run: async () => {
				const { name, slug, steps, repeat } = policy;
				const body = { name, slug, steps, repeat, isDefault: true };
				await call(api.PUT('/api/v1/escalation/{id}', { params: { path: { id: policy.id } }, body }));
				toast.ok(`Pages go through ${name} now.`);
				await oncall.refresh();
			}
		});

	const remove = (policy: EscalationPolicy) =>
		confirm({
			title: `Delete the policy ${policy.name}?`,
			body: policy.isDefault
				? "It's the one in use. Without it, Firstline pages every admin, waits 5 minutes and tries once more."
				: "It isn't in use, so nothing changes for pages.",
			action: 'Delete policy',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/escalation/{id}', { params: { path: { id: policy.id } } }));
				toast.ok(`${policy.name} deleted.`);
				await oncall.refresh();
			}
		});
</script>

{#snippet add(look: 'plain' | 'primary' = 'plain')}
	{#if session.can('admin')}<Button {look} icon={Plus} onclick={() => edit(undefined)}>Add an escalation policy</Button>{/if}
{/snippet}

<PageTitle title="Escalation · On call" />
<Loadable from={oncall}>
	{#snippet children(data)}
		{const isSet = $derived(data.policies.some((p) => p.isDefault))}
		<div class="max-w-4xl">
			{#if !isSet && data.policies.length}
				<Notice tone="warn" class="mb-8" title="No policy is in use">
					Until one is, Firstline pages every admin, waits 5 minutes and tries once more.
				</Notice>
			{/if}
			{#if data.policies.length}
				<div class="space-y-10">
					{#each sorted(data) as policy (policy.id)}
						<Section title={policy.name}>
							{#snippet actions()}
								{#if policy.isDefault}
									<span class="inline-flex items-center gap-1.5 font-medium text-ok-text">
										<Glyph shape="ok" class="text-ok" />In use
									</span>
								{:else}<span class="text-ink-2">Not in use</span>{/if}
								{#if policy.managed}<Managed />{/if}
								{#if session.can('admin') && !policy.managed}
									<Menu
										label="More for {policy.name}"
										items={[
											{ label: 'Edit', icon: Pencil, run: () => edit(policy) },
											...(policy.isDefault ? [] : [{ label: 'Use for pages', run: () => makeDefault(policy) }]),
											'line',
											{ label: 'Delete', icon: Trash2, danger: true, run: () => remove(policy) }
										]}
									/>
								{/if}
							{/snippet}
							<ol>
								{#each policy.steps as step, i (i)}
									<li class="grid grid-cols-[2.5rem_1fr] gap-x-3">
										<span class="sign figures text-3xl leading-none text-ink-3">{i + 1}</span>
										<div class="pb-5">
											<ul class="flex flex-wrap gap-x-7 gap-y-2 text-lg">
												{#each step.targets as target (target.kind + target.id)}
													<li>
														{#if target.kind === 'user'}<span class="font-semibold"><Person id={target.id} /></span>
														{:else}
															{const rota = $derived(rotaOf(data, target))}
															{#if rota}Whoever is on <a class="link font-semibold" href="{resolve('on-call/rotas')}#{rota.slug}">
																	{rota.name}
																</a>{:else}<span class="text-bad-text">A deleted rota</span>{/if}
														{/if}
													</li>
												{:else}<li class="text-ink-2">Nobody</li>{/each}
											</ul>
											<p class="mt-1 text-ink-2">
												{i === policy.steps.length - 1 ? 'Waits' : 'Then waits'}
												{spokenDuration(step.waitMinutes * 60)}{i === policy.steps.length - 1 ? ' for an answer' : ''}
											</p>
										</div>
									</li>
								{/each}
							</ol>
							<p class="border-t border-line pt-3">
								Goes through {policy.steps.length === 1 ? 'this' : 'these'}
								{policy.repeat === 1 ? 'once' : plural(policy.repeat, 'time')}, so it stops after
								{spokenDuration(roundMinutes(policy) * policy.repeat * 60)} without an answer. People outside their hours are passed
								over unless the page is urgent.
							</p>
						</Section>
					{/each}
				</div>
				<div class="mt-10">{@render add()}</div>
			{:else}
				<Empty title="No escalation policy yet">
					A policy says who is told first, how long to wait, and who comes next. Until there is one, Firstline pages every admin,
					waits 5 minutes and tries once more.
					{#snippet actions()}{@render add('primary')}{/snippet}
				</Empty>
			{/if}
		</div>
		<PolicyDialog bind:open={dialog} policy={editing} rotas={data.rotas} first={!isSet} onsaved={() => oncall.refresh()} />
	{/snippet}
</Loadable>
