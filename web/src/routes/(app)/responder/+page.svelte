<script lang="ts">
	import { resolve } from '$app/paths';
	import { api, call, type PagingSettings, type ResponderSettings, type ResponderStatus } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { plural } from '#lib/format.ts';
	import { cantSave, fromFiles, saveSettings } from '#lib/people/settings.ts';
	import SettingsLocked from '#lib/people/SettingsLocked.svelte';
	import { Button, confirm, Glyph, Loadable, PageTitle, Time, toast } from '#lib/ui/index.ts';
	import Engine from './Engine.svelte';
	import Mode from './Mode.svelte';
	import Work from './Work.svelte';

	const responder = resource((signal) => call(api.GET('/api/v1/responder', { signal })), {
		on: ['settings.changed', 'run.changed'],
		every: 1_000
	});
	const rules = resource((signal) => call(api.GET('/api/v1/policy/rules', { signal })), { on: ['settings.changed'] });

	/** Whether turning it on is all that's left to do. */
	const isSet = (status: ResponderStatus, settings: ResponderSettings) =>
		status.engines.some((e) => e.name === settings.engine && e.installed && e.signedIn);

	/** Which incidents page a person as they open while there's no responder. */
	const pagesNow = (from: PagingSettings['onOpenSeverity'] | undefined) =>
		({
			...{ auto: 'Major and critical ones page a person at once.', major: 'Major and critical ones page a person at once.' },
			critical: 'Critical ones page a person at once. The rest only do once they have been open for a while.',
			minor: 'Each of them pages a person at once.',
			never: 'None of them pages anybody as it opens, because your paging settings say so.'
		})[from ?? 'auto'];

	const off = () =>
		confirm({
			title: 'Turn the responder off?',
			effects: [
				'New incidents open as usual, but nobody looks at them until a person does.',
				pagesNow(shared.settings.data?.paging.onOpenSeverity)
			],
			action: 'Turn off',
			danger: true,
			run: async () => {
				await saveSettings('responder', { enabled: false });
				await responder.refresh();
				toast.ok('The responder is off.');
			}
		});
	async function on() {
		await saveSettings('responder', { enabled: true });
		await responder.refresh();
		toast.ok('The responder is on.');
	}
</script>

<PageTitle title="Setup · Responder" />
<Loadable from={responder}>
	{#snippet children(status)}
		<Loadable from={shared.settings}>
			{#snippet children({ responder: settings })}
				<div class="space-y-10">
					<div class="flex flex-wrap items-center justify-between gap-x-8 gap-y-4">
						<div class="min-w-0">
							<p class="sign flex items-center gap-3 text-2xl">
								{#if status.offAt}<Glyph shape="hold" class="text-idle" />Turned off from the command line
								{:else if status.ready}<Glyph shape="ok" class="text-ok" />Ready for the next incident
								{:else if !settings.enabled}<Glyph shape="hold" class="text-idle" />Turned off
								{:else}<Glyph shape="warn" class="text-warn" />Not ready{/if}
							</p>
							<p class="mt-1.5 text-ink-2">
								{#if status.offAt}Switched off <Time at={status.offAt} />. Run <code>firstline responder on</code> in the server container
									to clear the switch.
								{:else if status.ready && status.running}
									Working on <a class="link" href={resolve('incidents')}>
										{plural(status.running, 'incident')}
									</a> now.
								{:else if status.ready}Nothing to do right now.
								{:else if !settings.enabled && !isSet(status, settings)}Incidents wait for a person. Finish the steps below, then
									turn it on{fromFiles('responder') ? ' in your config files' : ''}.
								{:else if !settings.enabled}Incidents wait for a person. Everything below is kept.
								{:else}{status.problem} Until then, incidents go straight to a person.{/if}
							</p>
						</div>
						{#if !status.offAt && !cantSave('responder')}
							{#if settings.enabled}<Button onclick={off}>Turn off</Button>
							{:else}<Button look={isSet(status, settings) ? 'primary' : 'plain'} onclick={on}>Turn on</Button>{/if}
						{/if}
					</div>
					<SettingsLocked section="responder" class="" />

					<Engine {responder} {status} {settings} />
					<Mode {settings} {rules} />
					<Work {settings} engine={status.engines.find((e) => e.name === settings.engine)} />
				</div>
			{/snippet}
		</Loadable>
	{/snippet}
</Loadable>
