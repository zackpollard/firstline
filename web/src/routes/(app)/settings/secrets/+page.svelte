<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import { api, call } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { engineSecrets, secretUses } from '#lib/people/publishing.ts';
	import {
		Button,
		confirm,
		Dialog,
		Empty,
		Field,
		Form,
		form,
		Input,
		invalid,
		Loadable,
		Notice,
		PageTitle,
		Section,
		Textarea,
		toast
	} from '#lib/ui/index.ts';

	const secrets = resource((signal) => call(api.GET('/api/v1/secrets', { signal })), { on: ['settings.changed'] });
	const uses = $derived(secretUses(shared.settings.data));
	const missing = $derived(
		[...uses.keys()].filter((name) => !engineSecrets.has(name) && secrets.data && !secrets.data.includes(name))
	);

	let dialog = $state(false);
	let fixed = $state<string>();
	const draft = form({ name: '', value: '' }, async ({ name, value }) => {
		if (!/^[a-z0-9_]{1,64}$/.test(name)) throw invalid('name', 'Use lowercase letters, digits and underscores.');
		const known = secrets.data?.includes(name);
		await call(api.PUT('/api/v1/secrets/{name}', { params: { path: { name } }, body: { value } }));
		toast.ok(known ? `${name} has a new value.` : `${name} stored.`);
		await secrets.refresh();
	});
	function store(name?: string) {
		fixed = name;
		draft.reset({ name: name ?? '', value: '' });
		dialog = true;
	}

	const remove = (name: string) =>
		confirm({
			title: `Delete the secret ${name}?`,
			body: uses.has(name)
				? `${uses.get(name)!.join('. ')}. That stops working. Firstline can't bring the value back.`
				: "Nothing in these settings uses it. Firstline can't bring the value back.",
			action: 'Delete secret',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/secrets/{name}', { params: { path: { name } } }));
				toast.ok(`${name} deleted.`);
				await secrets.refresh();
			}
		});
</script>

{#snippet add()}<Button look="primary" icon={Plus} onclick={() => store()}>Store a secret</Button>{/snippet}

<PageTitle title="Secrets · Settings" />
<Section
	title="Secrets"
	help="Keys that other settings refer to by name. They're stored encrypted, and nobody can read them back, only replace them."
>
	{#snippet actions()}{#if secrets.data?.length}{@render add()}{/if}{/snippet}
	<Loadable from={secrets}>
		{#snippet children(list)}
			{#each missing as name (name)}
				<Notice tone="warn" class="mb-4" title="{name} isn't stored">
					{uses.get(name)!.join('. ')}, and that fails without it.
					{#snippet actions()}<Button size="small" onclick={() => store(name)}>Store it</Button>{/snippet}
				</Notice>
			{/each}
			{#if list.length}
				<ul class="divide-y divide-line border-y border-line">
					{#each list as name (name)}
						<li class="flex flex-wrap items-center justify-between gap-x-6 gap-y-2 py-3">
							<div class="min-w-0">
								<p class="font-mono font-semibold break-all">{name}</p>
								<p class="text-sm text-ink-2">{uses.get(name)?.join('. ') ?? 'Not used by any of these settings'}</p>
							</div>
							<div class="flex gap-2">
								<Button size="small" onclick={() => store(name)}>Replace</Button>
								<Button size="small" look="quiet" onclick={() => remove(name)}>Delete</Button>
							</div>
						</li>
					{/each}
				</ul>
			{:else}
				<Empty title="No secrets">
					The responder's API key ends up here when you <a class="link" href={resolve('responder')}> set it up </a>, and so do the
					keys for publishing copies of the status page.
					{#snippet actions()}{@render add()}{/snippet}
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Section>

<Dialog bind:open={dialog} title={fixed ? `${secrets.data?.includes(fixed) ? 'Replace' : 'Store'} ${fixed}` : 'Store a secret'}>
	<Form
		of={draft}
		submit={fixed && secrets.data?.includes(fixed) ? 'Replace secret' : 'Store secret'}
		ondone={() => (dialog = false)}
		oncancel={() => (dialog = false)}
	>
		{#if !fixed}
			<Field name="name" label="Name" help="Settings refer to it by this. An existing name gets the new value.">
				<Input mono bind:value={draft.values.name} />
			</Field>
		{/if}
		<Field name="value" label="Value" help="Firstline won't show it again.">
			<Textarea mono rows={3} bind:value={draft.values.value} />
		</Field>
	</Form>
</Dialog>
