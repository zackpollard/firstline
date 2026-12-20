<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { resolve } from '$app/paths';
	import { api, call, type Component, type EscalationPolicy, type OnCall, type PageTarget } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { listed, plural, spokenDuration } from '#lib/format.ts';
	import { roundMinutes, usersOf } from '#lib/people/ladder.ts';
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

	const components = $derived(shared.components.data ?? []);
	const using = (policy: EscalationPolicy) => usersOf(policy.id, components);
	/** What happens to pages about a component without a policy of its own while there's no default. */
	const without = 'Firstline pages every admin, waits 5 minutes and tries once more';

	const makeDefault = (policy: EscalationPolicy) =>
		confirm({
			title: `Make “${policy.name}” the default?`,
			body: "New pages go through it from now on, unless they're about a component with a policy of its own. Pages that are already out keep the policy they started with.",
			action: 'Make it the default',
			run: async () => {
				const { name, slug, steps, repeat } = policy;
				const body = { name, slug, steps, repeat, isDefault: true };
				await call(api.PUT('/api/v1/escalation/{id}', { params: { path: { id: policy.id } }, body }));
				toast.ok(`${name} is the default now.`);
				await oncall.refresh();
			}
		});

	const remove = (policy: EscalationPolicy) =>
		confirm({
			title: `Delete the policy ${policy.name}?`,
			body: policy.isDefault
				? `It's the default. Until another one is, ${without}, unless a component has a policy of its own.`
				: 'No component uses it, so nothing changes for pages.',
			action: 'Delete policy',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/escalation/{id}', { params: { path: { id: policy.id } } }));
				toast.ok(`${policy.name} deleted.`);
				await oncall.refresh();
			}
		});
</script>

{#snippet named(list: Component[])}
	{#each list as component, i (component.id)}{i === 0 ? '' : i === list.length - 1 ? ' and ' : ', '}<a
			class="link font-semibold"
			href={resolve(`components/${component.id}`)}
		>
			{component.name}
		</a>{/each}
{/snippet}
{#snippet add(look: 'plain' | 'primary' = 'plain')}
	{#if session.can('admin')}<Button {look} icon={Plus} onclick={() => edit(undefined)}>Add an escalation policy</Button>{/if}
{/snippet}

<PageTitle title="Escalation · On call" />
<Loadable from={oncall}>
	{#snippet children(data)}
		{const isSet = $derived(data.policies.some((p) => p.isDefault))}
		<div class="max-w-4xl">
			{#if data.policies.length}
				<p class="mb-6 max-w-prose text-ink-2">
					A page goes through the policy of the component that's most likely the cause. Components that have none use the default.
				</p>
			{/if}
			{#if !isSet && data.policies.length}
				<Notice tone="warn" class="mb-8" title="There's no default policy">
					For components without a policy of their own, {without}.
				</Notice>
			{/if}
			{#if data.policies.length}
				<div class="space-y-10">
					{#each sorted(data) as policy (policy.id)}
						{const its = $derived(using(policy))}
						<Section title={policy.name}>
							{#snippet actions()}
								{#if policy.isDefault}
									<span class="inline-flex items-center gap-1.5 font-medium text-ok-text">
										<Glyph shape="ok" class="text-ok" />The default
									</span>
								{:else if its.length}
									<span class="inline-flex items-center gap-1.5 font-medium text-ok-text">
										<Glyph shape="ok" class="text-ok" />In use
									</span>
								{:else if shared.components.data}<span class="text-ink-2">Not in use</span>{/if}
								{#if policy.managed}<Managed />{/if}
								{#if session.can('admin') && !policy.managed}
									<Menu
										label="More for {policy.name}"
										items={[
											{ label: 'Edit', icon: Pencil, run: () => edit(policy) },
											...(policy.isDefault ? [] : [{ label: 'Make it the default', run: () => makeDefault(policy) }]),
											'line',
											{
												label: 'Delete',
												icon: Trash2,
												danger: true,
												blocked: its.length > 0 && `${listed(its.map((c) => c.name))} ${its.length === 1 ? 'uses' : 'use'} it`,
												run: () => remove(policy)
											}
										]}
									/>
								{/if}
							{/snippet}
							<p class="mb-5 max-w-prose">
								{#if policy.isDefault}
									{#if its.length}Used by {@render named(its)}, and by every other component without a policy of its own.
									{:else}Used for every component without a policy of its own.{/if}
								{:else if its.length}Used by {@render named(its)}.
								{:else if shared.components.data}
									<span class="text-ink-2">
										No component uses it, so no page goes through it. Choose it when you edit a component, or make it the default.
									</span>
								{/if}
							</p>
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
					A policy says who is told first, how long to wait, and who comes next. Until there is one, {without}.
					{#snippet actions()}{@render add('primary')}{/snippet}
				</Empty>
			{/if}
		</div>
		<PolicyDialog bind:open={dialog} policy={editing} rotas={data.rotas} first={!isSet} onsaved={() => oncall.refresh()} />
	{/snippet}
</Loadable>
