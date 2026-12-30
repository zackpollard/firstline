<!-- Looks at a plugin's file before anything of it is stored. The same page updates one that's installed. -->
<script lang="ts">
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, call, type PluginLook } from '#lib/api/index.ts';
	import { visible } from '#lib/format.ts';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import Lines from '#lib/plugins/Lines.svelte';
	import Origin from '#lib/plugins/Origin.svelte';
	import { isAgain, ownPlugins, stepOf, textOf } from '#lib/plugins/plugins.ts';
	import Review from '#lib/plugins/Review.svelte';
	import Uses from '#lib/plugins/Uses.svelte';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		confirm,
		Field,
		FileInput,
		Form,
		form,
		Input,
		invalid,
		Notice,
		PageHeader,
		Section,
		toast
	} from '#lib/ui/index.ts';

	let look = $state.raw<PluginLook>();
	let picked: File | undefined;
	/** What was looked at, to do it again. */
	let asked: Parameters<typeof lookAt>[0];
	const lookAt = (body: { file: string; name: string } | { address: string }) => call(api.POST('/api/v1/plugins/look', { body }));
	/** What's wrong with a file, each with its place in it. */
	let problems = $state.raw<string[]>([]);

	const ask = form({ file: '', address: '' }, async ({ address }) => {
		problems = [];
		if (!picked === !address.trim()) throw invalid('file', 'Choose a file or enter an address, one of them.');
		try {
			asked = picked ? { file: await textOf(picked), name: picked.name.slice(0, 300) } : { address: address.trim() };
			look = await lookAt(asked);
		} catch (error) {
			if (!(error instanceof ApiError)) throw error;
			const at = picked ? 'file' : 'address';
			const wrong = error.fields['file'];
			if (wrong) {
				problems = wrong.split('\n');
				throw invalid(at, 'This can’t be installed. What’s wrong with it is below.');
			}
			throw error.status === 422 && !Object.keys(error.fields).length ? invalid(at, error.message) : error;
		}
		await toTop();
	});

	/** The page is another one now, for everybody who can't see that. */
	async function toTop() {
		window.scrollTo(0, 0);
		await tick();
		document.querySelector<HTMLElement>('h1')?.focus();
	}

	/** Somebody was faster, so what's on screen isn't what this file would do any more. */
	async function outdated(error: ApiError) {
		look = await lookAt(asked);
		toast.error(error.status === 404 ? 'Somebody removed this plugin meanwhile. Look at the file again.' : error);
		await toTop();
	}

	let review = $state<ReturnType<typeof Review>>();
	async function another() {
		const sure =
			!review?.changed() ||
			(await confirm({
				title: 'Look at another file?',
				body: "What you ticked and entered here isn't kept.",
				action: 'Look at another file'
			}));
		if (!sure) return;
		look = undefined;
		picked = undefined;
		ask.reset({ file: '', address: '' });
		await toTop();
	}

	const back = { href: resolve('settings/plugins'), label: 'Plugins' };
	const step = $derived(look && stepOf(look));
	const news = $derived(look?.lines.filter((line) => line.new) ?? []);
	const title = $derived(
		!look
			? 'Add a plugin'
			: step === 'install'
				? `Install ${visible(look.name)} ${look.version}?`
				: step === 'update'
					? isAgain(look)
						? `Install ${visible(look.name)} ${look.version} again?`
						: look.doubts.length
							? `Replace ${look.id} ${look.installed} with this file?`
							: `Update ${visible(look.name)} from ${look.installed} to ${look.version}?`
					: `${visible(look.name)} ${look.version}`
	);
</script>

{#if !session.can('admin')}
	<PageHeader title="Add a plugin" {back} />
	<NeedsRole role="admin" what="This page" />
{:else if !look}
	<PageHeader
		{title}
		{back}
		lede="Choose the file, or say where it is. You see what's in it before anything is stored. If you have an earlier version, this updates it."
	/>
	<div class="max-w-xl">
		<Form of={ask} submit="Look at it" oncancel={() => void goto(back.href)}>
			<Field name="file" label="File" optional help="It ends in .json, such as acme-1.0.0.json.">
				<FileInput accept=".json,application/json" onpick={(file) => ((picked = file), (ask.values.file = file?.name ?? ''))} />
			</Field>
			<Field name="address" label="Or its address" optional help="It has to start with https://.">
				<Input type="url" mono autocomplete="off" bind:value={ask.values.address} />
			</Field>
		</Form>
		{#if problems.length}
			<Notice tone="bad" title="What's wrong with the file" class="mt-6">
				<ul class="space-y-1.5 text-ink">
					{#each problems as problem, i (i)}<li class="wrap-anywhere">{visible(problem)}</li>{/each}
				</ul>
				{#if problems.some((problem) => /^[a-z]\S*: /.test(problem))}
					<p class="mt-2">
						Tell whoever made it. If that's you, <code class="font-mono text-sm">firstline plugin test</code> finds all of these.
					</p>
				{/if}
			</Notice>
		{/if}
		<p class="mt-6 text-sm text-ink-2">
			Whoever made a plugin gives you its file. Firstline's own, such as the ones for Immich, Home Assistant and Scrutiny, are
			<a class="link" href={ownPlugins} target="_blank" rel="noopener noreferrer">on GitHub</a>. Open one there and choose
			Download raw file, or copy the address of Raw.
		</p>
	</div>
{:else}
	{const looked = $derived(look)}
	<PageHeader {title} {back}>
		{#snippet actions()}<Button onclick={another}>Look at another file</Button>{/snippet}
	</PageHeader>
	{#if step === 'more'}
		<Notice title="You have this one already">
			It's the same file, to the last character.
			{#snippet actions()}<Button href={resolve(`settings/plugins/${looked.id}`)}>Go to {visible(looked.name)}</Button>{/snippet}
		</Notice>
	{:else}
		{#if isAgain(looked)}
			<Notice title="It's the file that's installed" class="mb-8 max-w-2xl">
				Firstline can't use it as it is: {visible(looked.installedProblem)} What came from it stays as it is. Only tick what you want
				besides that.
			</Notice>
		{/if}
		{#if looked.doubts.length}
			<Notice tone="warn" title="This may not be the next version of what you have" class="mb-8 max-w-2xl">
				<ul class="space-y-1.5">
					{#each looked.doubts as doubt (doubt)}<li class="wrap-anywhere">{visible(doubt)}</li>{/each}
				</ul>
				{#if looked.items.length}<p class="mt-1.5">So nothing is ticked, and no login is chosen for what you tick.</p>{/if}
			</Notice>
		{/if}
		<div class="mb-8 max-w-2xl space-y-3 empty:hidden"><Uses look={looked} /></div>
		<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_21rem] lg:grid-rows-[auto_1fr]">
			<Section
				title={step === 'install' || isAgain(looked)
					? 'What you agree to'
					: looked.doubts.length
						? "What you haven't agreed to yet"
						: `New since ${looked.installed}`}
			>
				{#if step === 'install' || isAgain(looked)}
					<Lines lines={looked.lines} />
				{:else}
					{#if news.length}<Lines lines={news} />{:else}<p>Nothing. It says the same here as the one you have.</p>{/if}
					{#if looked.provides.length}
						<p class="mt-3 max-w-prose text-ink-2">
							What its code does within that may have changed, and Firstline can't tell you how. The author's page may.
						</p>
					{/if}
					{#if news.length < looked.lines.length}
						<details class="mt-3">
							<summary class="inline-block cursor-pointer text-ink-2 underline underline-offset-4 hover:text-ink">
								What you agreed to before
							</summary>
							<div class="mt-3"><Lines lines={looked.lines.filter((line) => !line.new)} /></div>
						</details>
					{/if}
				{/if}
			</Section>
			<Section title="Where it's from" class="lg:col-start-2 lg:row-span-2 lg:row-start-1">
				<Origin of={looked} />
				<p class="mt-3 text-sm text-ink-2">
					Whoever wrote the file wrote the names in it too. Firstline can't check them, so only add a plugin from somebody you
					trust.
				</p>
			</Section>
			<div class="min-w-0 lg:col-start-1">
				{#if looked.managed}
					<Notice title="The config files pin another version">
						Change its address and SHA-256 under plugins there. This page can't put another file in its place.
					</Notice>
				{:else}
					{#key looked}
						<Review
							bind:this={review}
							look={looked}
							file={() => Promise.resolve(looked.file)}
							onoutdated={outdated}
							oncancel={another}
							ondone={async (installed) => {
								toast.ok(
									step === 'update'
										? `${visible(installed.name)} is ${installed.version} now.`
										: `${visible(installed.name)} is installed.`
								);
								await goto(resolve(`settings/plugins/${installed.id}`));
							}}
						/>
					{/key}
				{/if}
			</div>
		</div>
	{/if}
{/if}
