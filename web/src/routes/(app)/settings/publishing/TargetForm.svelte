<!-- The form for one place to publish to. Keys typed here are stored as a secret that only this target uses. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call, type PublishTarget } from '#lib/api/index.ts';
	import { slugify } from '#lib/format.ts';
	import { s3Secret, secretNameFor, targetBody, targetKinds, type TargetKind } from '#lib/people/publishing.ts';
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
			...{ id: target?.id ?? '', kind: target?.kind ?? ('s3' as TargetKind), enabled: target?.enabled ?? true },
			...{
				path: target?.path ?? '',
				endpoint: target?.endpoint ?? '',
				region: target?.region ?? '',
				bucket: target?.bucket ?? ''
			},
			...{ prefix: target?.prefix ?? '', repository: target?.repository ?? '', branch: target?.branch ?? '' },
			...{ secretName: target?.secretName ?? NEW, accessKey: '', secretKey: '', token: '' }
		})),
		async ({ accessKey, secretKey, token, ...values }) => {
			const id = target?.id ?? slugify(values.id);
			if (!id) throw invalid('id', 'Fill this in.');
			if (!target && all.some((t) => t.id === id)) throw invalid('id', 'Another place already has this name.');
			const needed = { s3: 'bucket', github: 'repository', directory: 'path' } as const;
			if (!values[needed[values.kind]].trim()) throw invalid(needed[values.kind], 'Fill this in.');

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
			if (values.kind !== 'directory' && values.secretName === NEW) {
				if (values.kind === 's3' && !accessKey) throw invalid('accessKey', 'Fill this in.');
				if (values.kind === 's3' && !secretKey) throw invalid('secretKey', 'Fill this in.');
				if (values.kind === 'github' && !token) throw invalid('token', 'Fill this in.');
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
				const value = values.kind === 's3' ? s3Secret(accessKey, secretKey) : token.trim();
				await call(api.PUT('/api/v1/secrets/{name}', { params: { path: { name: own.secretName } }, body: { value } }));
			}
			await change(place);
			await onsaved();
			toast.ok(`${id} ${target ? 'saved' : 'added'}. The first copy goes out in a moment.`);
		}
	);

	const kinds = (Object.keys(targetKinds) as TargetKind[]).map((value) => ({ value, ...targetKinds[value] }));
	const keys = $derived([
		{ value: NEW, label: 'Enter new keys' },
		...[
			...new Set([...secrets.filter((name) => name !== 'anthropic_api_key'), ...(target?.secretName ? [target.secretName] : [])])
		].map((name) => ({
			value: name,
			label: secrets.includes(name) ? `The stored secret ${name}` : `${name}, which isn't stored`
		}))
	]);
</script>

<Form of={draft} submit={target ? 'Save' : 'Add this place'} ondone={onclose} oncancel={onclose}>
	{#if !target}
		<Field name="id" label="Name" help="A short one, to tell places apart."><Input bind:value={draft.values.id} /></Field>
		<Field name="kind" label="Publish to" group><Choice bind:value={draft.values.kind} options={kinds} /></Field>
	{/if}
	{#if draft.values.kind === 'directory'}
		<Field
			name="path"
			label="Folder"
			help="As Firstline sees it. In a container, that's a path inside it, so mount a folder there."
		>
			<Input mono bind:value={draft.values.path} />
		</Field>
	{:else if draft.values.kind === 's3'}
		<Field name="bucket" label="Bucket"><Input mono bind:value={draft.values.bucket} /></Field>
		<Field
			name="endpoint"
			label="Endpoint"
			optional
			help="The provider's S3 address, starting with https://. Leave it empty for Amazon."
		>
			<Input type="url" mono bind:value={draft.values.endpoint} />
		</Field>
		<Field name="region" label="Region" optional><Input mono bind:value={draft.values.region} class="w-48!" /></Field>
	{:else}
		<Field name="repository" label="Repository" help="As owner/name."><Input mono bind:value={draft.values.repository} /></Field>
		<Field name="branch" label="Branch" optional help="The one GitHub Pages serves. gh-pages when it's empty.">
			<Input mono bind:value={draft.values.branch} class="w-48!" />
		</Field>
	{/if}
	{#if draft.values.kind !== 'directory'}
		<Field name="prefix" label="Subfolder" optional help="Only if the page isn't at the top.">
			<Input mono bind:value={draft.values.prefix} class="w-64!" />
		</Field>
		<Field name="secretName" label={draft.values.kind === 's3' ? 'Keys' : 'Access token'}>
			<Select bind:value={draft.values.secretName} options={keys} />
		</Field>
		{#if draft.values.secretName === NEW}
			{#if draft.values.kind === 's3'}
				<div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
					<Field name="accessKey" label="Access key"><Input mono autocomplete="off" bind:value={draft.values.accessKey} /></Field>
					<Field name="secretKey" label="Secret key">
						<PasswordInput autocomplete="off" bind:value={draft.values.secretKey} />
					</Field>
				</div>
			{:else}
				<Field
					name="token"
					label="Token"
					help="A fine-grained token that may read and write the contents of this one repository."
				>
					<PasswordInput autocomplete="off" bind:value={draft.values.token} />
				</Field>
			{/if}
		{/if}
	{/if}
</Form>
