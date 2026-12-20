<!-- How the public page presents itself, with a sketch of the result beside the form. -->
<script lang="ts">
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import { untrack } from 'svelte';
	import type { StatusPageSettings } from '#lib/api/index.ts';
	import { adminsOnly, saveSettings } from '#lib/people/settings.ts';
	import { zoneName } from '#lib/people/zoned.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		Checkbox,
		Field,
		Form,
		form,
		Input,
		invalid,
		Section,
		TagInput,
		TimezoneSelect,
		toast
	} from '#lib/ui/index.ts';

	let { settings }: { settings: StatusPageSettings } = $props();

	const page = form(
		untrack(() => ({
			...settings,
			privateMatches: [...settings.privateMatches],
			historyDays: settings.historyDays as number | null
		})),
		async (values) => {
			// The server takes these as they are, and the page then leaves them out.
			if (values.logoUrl && !/^(https:\/\/|\/(?!\/))/.test(values.logoUrl))
				throw invalid('logoUrl', 'Start it with https://, or with / for a file on this server.');
			if (values.supportUrl && !/^(https?:\/\/|mailto:)\S/.test(values.supportUrl))
				throw invalid('supportUrl', 'Start it with https:// or mailto:.');
			await saveSettings('statusPage', values as StatusPageSettings);
			toast.ok('Saved. The public page shows it within a minute.');
		}
	);
	const now = $derived(page.values);
	const accent = $derived(/^#[0-9a-f]{6}$/i.test(now.accentColor) ? now.accentColor : settings.accentColor);
</script>

<div class="grid grid-cols-1 gap-x-12 gap-y-10 xl:grid-cols-[minmax(0,1fr)_22rem]">
	<Section title="Status page" help="What visitors see.">
		{#snippet actions()}<Button size="small" icon={ExternalLink} href={session.me.statusUrl} target="_blank">
				Open the page
			</Button>{/snippet}
		<Form of={page} look={page.dirty ? 'primary' : 'plain'} submit="Save status page" blocked={adminsOnly()} guard>
			<Field name="title" label="Title" help="Usually the name of your home, group or company.">
				<Input bind:value={page.values.title} />
			</Field>
			<Field name="description" label="Description" optional help="One line at the bottom of the page.">
				<Input bind:value={page.values.description} />
			</Field>
			<Field
				name="accentColor"
				label="Accent colour"
				help="For the mark beside the title and for links. Statuses keep their own colours."
			>
				<div class="flex items-center gap-2.5">
					<input
						type="color"
						aria-label="Pick the accent colour"
						bind:value={() => accent, (next) => (page.values.accentColor = next)}
						class="h-9.5 w-12 shrink-0 rounded-md border border-line-strong bg-surface p-1 pointer-coarse:h-11"
					/>
					<Input mono bind:value={page.values.accentColor} class="w-32!" />
				</div>
			</Field>
			<Field name="logoUrl" label="Logo" optional help="Its address, starting with https://, or a path on this server.">
				<Input type="url" mono bind:value={page.values.logoUrl} />
			</Field>
			<Field
				name="supportUrl"
				label="Where people get help"
				optional
				help="A page, or mailto: and an email address. It becomes the link “Get help”."
			>
				<Input mono bind:value={page.values.supportUrl} />
			</Field>
			<Field name="timezone" label="Time zone" help="The page shows its times in this zone.">
				<TimezoneSelect bind:value={page.values.timezone} />
			</Field>
			<Field name="historyDays" label="Days of past incidents">
				<Input type="number" min="7" max="365" bind:value={page.values.historyDays} class="figures w-24!" />
			</Field>
			<Checkbox
				bind:checked={page.values.showUptime}
				label="Show uptime"
				help="A bar for each of the last days, and a percentage, beside every component."
			/>
			<Checkbox
				bind:checked={page.values.subscriptions}
				label="Let visitors subscribe by email"
				help="They confirm their address first. It needs an email server, which is set where Firstline is started."
			/>
			<Field
				name="privateMatches"
				label="Words that must never go public"
				optional
				help="Such as internal domains. A public update by the responder that holds one is turned back. Addresses, hosts and secrets are always caught."
			>
				<TagInput bind:value={page.values.privateMatches} />
			</Field>
		</Form>
	</Section>

	<div class="xl:sticky xl:top-6 xl:self-start">
		<p class="mb-2 text-sm text-ink-2">A sketch of the page</p>
		<div class="overflow-hidden border border-line-strong bg-surface text-[0.8125rem]" aria-hidden="true">
			<div class="flex items-center justify-between gap-4 px-4 py-3">
				<p class="flex min-w-0 items-center gap-2 font-semibold">
					<span class="h-4 w-1 shrink-0" style:background={accent}></span>
					{#if now.logoUrl}<span
							class="shrink-0 rounded-sm border border-dashed border-line-strong px-1 text-xs font-normal text-ink-2"
						>
							logo
						</span>{/if}
					<span class="truncate">{now.title || 'No title yet'}</span>
				</p>
				<p class="flex shrink-0 gap-2.5 text-xs">
					<span class="underline">History</span>{#if now.subscriptions}<span class="underline">
							Get updates
						</span>{/if}{#if now.supportUrl}<span class="underline">Get help</span>{/if}
				</p>
			</div>
			<div class="bg-ok px-4 py-6"><p class="sign text-2xl text-ground">Everything is working</p></div>
			<div class="space-y-3 px-4 py-4">
				{#each ['Photos', 'Mail'] as name (name)}
					<div>
						<p class="flex justify-between font-semibold"><span>{name}</span><span class="text-ok-text">Working</span></p>
						{#if now.showUptime}
							<div class="mt-1.5 flex h-3 gap-px">
								{#each { length: 45 }, i (i)}<span class="flex-1 bg-ok"></span>{/each}
							</div>
						{/if}
					</div>
				{/each}
			</div>
			<div class="border-t border-line px-4 py-3 text-xs text-ink-2">
				{#if now.description}<p>{now.description}</p>{/if}
				<p><span class="underline decoration-2 underline-offset-2" style:text-decoration-color={accent}>History</span></p>
				<p>Times are in {zoneName(now.timezone)}.</p>
			</div>
		</div>
	</div>
</div>
