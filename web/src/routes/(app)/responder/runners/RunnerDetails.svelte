<!-- One host: how it's doing, and what the responder can do there. -->
<script lang="ts">
	import { fieldsOf } from '../../incidents/[id]/toolform.ts';
	import type { Runner, ToolSpec } from '#lib/api/index.ts';
	import { plural, spokenDuration, visible } from '#lib/format.ts';
	import RunnerState from '#lib/people/RunnerState.svelte';
	import { addressesOf, asksForTheRest, onlyIfApproved, toolsOf } from '#lib/requests/runners.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Empty, Facts, Status, Time } from '#lib/ui/index.ts';
	import { words } from '#lib/words.ts';

	let { runner }: { runner: Runner } = $props();

	const scripts = $derived(runner.tools.find((t) => t.name === 'run_command'));
	const network = $derived(runner.tools.find((t) => t.name === 'docker_network_connect'));
	const permissions = $derived(
		[
			scripts?.commandContainers?.length && 'Scripts inside ' + scripts.commandContainers.map(visible).join(', '),
			scripts?.commandUid && 'Scripts as user ' + scripts.commandUid,
			network?.commandNetworks?.length && 'Connecting containers to ' + network.commandNetworks.map(visible).join(', ')
		]
			.filter(Boolean)
			.join(' · ')
	);
	const kinds = Object.keys(words.toolClass) as ToolSpec['class'][];
	const groups = $derived(
		kinds.flatMap((kind) => {
			const tools = toolsOf(runner).filter((t) => t.class === kind);
			return tools.length ? [{ kind, tools }] : [];
		})
	);
	const addresses = $derived(addressesOf(runner));
	const spoken = (ms: number) => (ms % 1000 ? plural(ms, 'millisecond') : spokenDuration(ms / 1000));
	const labels = $derived(Object.entries(runner.labels).map(([name, value]) => `${name}: ${value}`));
</script>

{#snippet state()}<RunnerState {runner} />{/snippet}
{#snippet seen()}{#if runner.lastSeenAt}<Time at={runner.lastSeenAt} />{:else}Never{/if}{/snippet}
{#snippet since()}<Time at={runner.connectedAt!} />{/snippet}
{#snippet cut()}<Time at={runner.revokedAt!} />{/snippet}
{#snippet enrolled()}<Time at={runner.createdAt} />{/snippet}
{#snippet version()}
	{runner.version}{#if session.me.version !== runner.version && session.me.version !== 'demo'}<span class="text-ink-2">
			, the server is {session.me.version}
		</span>{/if}
{/snippet}

<Facts
	facts={[
		{ label: 'State', value: state },
		runner.online && !!runner.connectedAt && { label: 'Connected', value: since },
		!runner.online && { label: 'Last seen', value: seen },
		!!runner.revokedAt && { label: 'Cut off', value: cut },
		{ label: 'System', value: `${runner.os}, ${runner.arch}` },
		{ label: 'Runner version', value: version },
		{ label: 'Labels', value: labels.map(visible).join(', ') },
		{ label: 'Enrolled', value: enrolled }
	]}
/>
<h3 class="mt-8 text-lg">What the responder can do here</h3>
{#if asksForTheRest(runner)}
	<p class="mt-2">
		This host lets the responder ask for everything that isn’t listed. A person approves it each time, unless they allowed it for
		the rest of the incident or one of your rules allows exactly that.
	</p>
{/if}
<p class="mt-2 text-sm text-ink-2 wrap-anywhere">
	{#if permissions}{permissions}. Each one needs a person, unless a rule allows exactly that.
	{:else}This runner doesn’t offer responder-written scripts.{/if}
</p>
{#if groups.length}
	{#each groups as { kind, tools } (kind)}
		<div class="mt-4 border-t border-line pt-3">
			<Status group="toolClass" value={kind} />
			<dl class="mt-2 space-y-2.5">
				{#each tools as tool (tool.name)}
					<div>
						<dt class="font-mono text-sm font-semibold">{visible(tool.name)}</dt>
						<dd class="text-sm text-ink-2">
							{visible(tool.description)}
							{#if onlyIfApproved(runner, tool)}Its file doesn’t switch this on, so it counts as not listed.{/if}
							{#if tool.name.startsWith('script_')}
								{#each fieldsOf(tool) as field (field.name)}
									<p class="wrap-anywhere">
										<strong>{visible(field.name)}</strong>
										{field.required ? '(required)' : '(optional)'} — {visible(field.help)}
										{visible(field.choices.join(', '))}
									</p>
								{/each}
							{/if}
							{#if tool.scriptTimeoutMs}The runner stops it after {spoken(tool.scriptTimeoutMs)}.{/if}
						</dd>
					</div>
				{/each}
			</dl>
		</div>
	{/each}
	<p class="mt-5 text-sm text-ink-2">
		The file on the host decides what's on this list. Your rules decide which of them it may use without asking.
	</p>
{:else}
	<Empty title="Nothing">Its own file on the host has every tool switched off, or it was cut off.</Empty>
{/if}
<h3 class="mt-8 text-lg">Where it sends requests</h3>
{#if addresses?.length}
	<ul class="mt-2 space-y-1 font-mono text-sm wrap-anywhere">
		{#each addresses as address (address)}<li>{visible(address)}</li>{/each}
	</ul>
	<p class="mt-2 text-sm text-ink-2">
		Only the requests under Connected tools can use these. The file on the host decides what's listed.
	</p>
{:else}
	<p class="mt-2 text-sm text-ink-2">
		{addresses ? 'Its file on the host lists no address under requests.' : 'This runner is too old to send requests.'}
	</p>
{/if}
