<!-- The form for one place to publish to. Keys typed here are stored as a secret that only this target uses. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call, type PublishTarget } from '#lib/api/index.ts';
	import { byline, choices, providerOf } from '#lib/config/catalog.ts';
	import { slugify } from '#lib/format.ts';
	import {
		credentialOf,
		credentialSecret,
		engineSecrets,
		secretNameFor,
		targetBody,
		targetFields
	} from '#lib/people/publishing.ts';
	import { Choice, Field, Form, form, Input, invalid, PasswordInput, Select, toast } from '#lib/ui/index.ts';

	interface Props {
		target: PublishTarget | undefined;
		all: readonly PublishTarget[];
		/** Changes the list of places, starting from the newest copy. */
		change: (edit: (list: PublishTarget[]) => PublishTarget[]) => Promise<void>;
		secrets: readonly string[];
		onsaved: () => Promise<unknown>;
		onclose: () => void;
	}
	let { target, all, change, secrets, onsaved, onclose }: Props = $props();

	const NEW = '';
	/** Where keys typed here were stored, so a second try replaces those instead of storing more. */
	let keptAs: string | undefined;
	const draft = form(
		untrack(() => ({
			...{ id: target?.id ?? '', kind: target?.kind ?? choices('targets')[0]!.value, enabled: target?.enabled ?? true },
			...{
				path: target?.path ?? '',
				endpoint: target?.endpoint ?? '',
				region: target?.region ?? '',
				bucket: target?.bucket ?? ''
			},
			...{ prefix: target?.prefix ?? '', repository: target?.repository ?? '', branch: target?.branch ?? '' },
			...{ secretName: target?.secretName ?? NEW, credential: {} as Record<string, string> }
		})),
		async ({ credential, ...values }) => {
			const id = target?.id ?? slugify(values.id);
			if (!id) throw invalid('id', 'Fill this in.');
			if (!target && all.some((t) => t.id === id)) throw invalid('id', 'Another place already has this name.');
			for (const field of targetFields(values.kind)) {
				if (field.required && !values[field.name].trim()) throw invalid(field.name, 'Fill this in.');
			}

			const own = { ...values, id };
			const place = (list: PublishTarget[]) => {
				const index = list.findIndex((t) => t.id === id);
				if (!target) {
					if (index >= 0) throw invalid('id', 'Another place already has this name.');
					return [...list, own];
				}
				if (index < 0) throw new ApiError(409, 'Someone removed this place in the meantime.');
				if (JSON.stringify(targetBody(list[index]!)) !== JSON.stringify(targetBody(target)))
					throw new ApiError(
						409,
						'Someone changed this place in the meantime. Close this and open it again to see how it is now.'
					);
				return list.with(index, own);
			};
			const needed = credentialOf(values.kind)?.fields;
			if (needed && values.secretName === NEW) {
				for (const field of needed) {
					if (field.required && !credential[field.name]) throw invalid(field.name, 'Fill this in.');
				}
				// Looked at first, so keys aren't stored for a change that's refused, or over keys that something else uses.
				const { publish } = await call(api.GET('/api/v1/settings'));
				place(publish.targets);
				const stored = await call(api.GET('/api/v1/secrets'));
				keptAs = secretNameFor(
					id,
					publish.targets,
					stored.filter((name) => name !== keptAs)
				);
				own.secretName = keptAs;
				const value = credentialSecret(needed, credential);
				await call(api.PUT('/api/v1/secrets/{name}', { params: { path: { name: own.secretName } }, body: { value } }));
			}
			await change(place);
			await onsaved();
			toast.ok(`${id} ${target ? 'saved' : 'added'}. The first copy goes out in a moment.`);
		}
	);

	const by = $derived(byline(providerOf('targets', draft.values.kind)));
	const credential = $derived(credentialOf(draft.values.kind));
	const wide: Record<string, string> = { medium: 'w-64!', short: 'w-48!' };
	const keys = $derived([
		{ value: NEW, label: 'Enter new keys' },
		...[
			...new Set([...secrets.filter((name) => !engineSecrets.has(name)), ...(target?.secretName ? [target.secretName] : [])])
		].map((name) => ({
			value: name,
			label: secrets.includes(name) ? `The stored secret ${name}` : `${name}, which isn't stored`
		}))
	]);
</script>

<Form of={draft} submit={target ? 'Save' : 'Add this place'} ondone={onclose} oncancel={onclose}>
	{#if !target}
		<Field name="id" label="Name" help="A short one, to tell places apart."><Input bind:value={draft.values.id} /></Field>
		<Field name="kind" label="Publish to" group><Choice bind:value={draft.values.kind} options={choices('targets')} /></Field>
	{/if}
	{#if by}<p class="text-sm text-ink-2">{by}. It gets what you enter here.</p>{/if}
	{#each targetFields(draft.values.kind) as field (field.name)}
		<Field name={field.name} label={field.label} optional={!field.required} help={field.help}>
			<Input
				type={field.type === 'url' ? 'url' : 'text'}
				mono
				bind:value={draft.values[field.name]}
				class={wide[field.width ?? ''] ?? ''}
			/>
		</Field>
	{/each}
	{#if credential}
		<Field name="secretName" label={credential.label}>
			<Select bind:value={draft.values.secretName} options={keys} />
		</Field>
		{#if draft.values.secretName === NEW}
			<div class={['grid grid-cols-1 gap-5', credential.fields.length > 1 && 'sm:grid-cols-2']}>
				{#each credential.fields as field (field.name)}
					<Field name={field.name} label={field.label} optional={!field.required} help={field.help}>
						{#if field.type === 'secret'}
							<PasswordInput
								autocomplete="off"
								bind:value={
									() => draft.values.credential[field.name] ?? '', (next) => (draft.values.credential[field.name] = next)
								}
							/>
						{:else}
							<Input
								mono
								autocomplete="off"
								bind:value={
									() => draft.values.credential[field.name] ?? '', (next) => (draft.values.credential[field.name] = next)
								}
							/>
						{/if}
					</Field>
				{/each}
			</div>
		{/if}
	{/if}
</Form>
