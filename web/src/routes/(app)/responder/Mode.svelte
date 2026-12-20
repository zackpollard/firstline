<!-- How much the responder may do by itself, with what the rules make of each mode side by side. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { PolicyRule, ResponderSettings } from '#lib/api/index.ts';
	import type { Resource } from '#lib/data/index.ts';
	import { listed } from '#lib/format.ts';
	import { classAnswer, type Mode, type ToolClass } from '#lib/people/rules.ts';
	import { adminsOnly, saveSettings } from '#lib/people/settings.ts';
	import { Button, Choice, confirm, Loadable, Section, Status, toast } from '#lib/ui/index.ts';
	import { word } from '#lib/words.ts';

	let { settings, rules }: { settings: ResponderSettings; rules: Resource<PolicyRule[]> } = $props();

	let chosen = $state<Mode>();
	const mode = $derived(chosen ?? settings.mode);
	const modes: Mode[] = ['observe', 'assist', 'autonomous'];

	const help: Record<Mode, string> = {
		observe:
			'It looks at logs, containers and disks, works out what is wrong, and suggests what to do. Anything that changes something asks you first, even if a rule allows it.',
		assist: 'It also does what your rules allow, such as restarting a stuck container, and asks you about the rest.',
		autonomous: 'It also does what your rules allow only in this mode. What a rule forbids stays forbidden.'
	};
	const kinds: { kind: ToolClass; label: string; example: string }[] = [
		{ kind: 'read', label: 'Looking', example: 'Reading logs, container state, disk space' },
		{ kind: 'operate', label: 'Restarting', example: 'Restarts and other nudges that can be undone' },
		{ kind: 'write', label: 'Changing', example: 'Data and configuration, such as a quota' },
		{ kind: 'dangerous', label: 'Arbitrary commands', example: 'Anything a shell can do' }
	];
	const says = { allow: 'Does it', ask: 'Asks first', deny: 'Never' };
	const narrower = (all: readonly PolicyRule[]) => [
		...new Set(kinds.flatMap(({ kind }) => classAnswer(all, kind, mode).exceptions.map((rule) => rule.name)))
	];

	async function save() {
		const to = mode;
		const go = async () => {
			await saveSettings('responder', { mode: to });
			chosen = undefined;
			toast.ok(`The responder is in ${word('mode', to).label.toLowerCase()} mode.`);
		};
		if (modes.indexOf(to) < modes.indexOf(settings.mode)) return go();
		await confirm({
			title: `Switch to ${word('mode', to).label.toLowerCase()} mode?`,
			body: 'It applies at once, also to incidents the responder is working on now.',
			action: `Switch to ${word('mode', to).label.toLowerCase()}`,
			run: go
		});
	}
</script>

<Section
	title="Mode"
	help="How much it may do without asking. Taking an incident yourself always puts it in observe mode for that incident."
>
	<div class="grid grid-cols-1 gap-x-12 gap-y-7 xl:grid-cols-[minmax(0,5fr)_minmax(0,6fr)]">
		<div>
			<fieldset disabled={!!adminsOnly()}>
				<legend class="sr-only">Mode</legend>
				<Choice
					bind:value={() => mode, (next) => (chosen = next === settings.mode ? undefined : next)}
					options={modes.map((value) => ({
						value,
						label: word('mode', value).label,
						help: help[value],
						disabled: !!adminsOnly()
					}))}
				/>
			</fieldset>
			{#if chosen}
				<div class="mt-4 flex gap-2.5">
					<Button look="primary" onclick={save}>Switch to {word('mode', chosen).label.toLowerCase()}</Button>
					<Button look="quiet" onclick={() => void (chosen = undefined)}>
						Keep {word('mode', settings.mode).label.toLowerCase()}
					</Button>
				</div>
			{/if}
		</div>

		<div class="min-w-0">
			<Loadable from={rules} rows={4}>
				{#snippet children(all)}
					<table class="w-full border-collapse text-left">
						<caption class="pb-2 text-left text-ink-2">What your rules make of it</caption>
						<thead>
							<tr class="border-b border-line-strong align-bottom">
								<th class="max-sm:hidden"><span class="sr-only">Kind of action</span></th>
								{#each modes as each (each)}
									<th
										scope="col"
										class={[
											'w-[6.75rem] px-2.5 py-2 text-sm font-semibold max-sm:w-1/3',
											each === mode ? 'bg-ink text-ground' : 'text-ink-2'
										]}
									>
										{word('mode', each).label}
									</th>
								{/each}
							</tr>
						</thead>
						<tbody>
							{#each kinds as { kind, label, example } (kind)}
								<tr class="sm:hidden">
									<th scope="rowgroup" colspan="3" class="pt-3 pb-1 font-normal"><span class="font-semibold">{label}</span></th>
								</tr>
								<tr class="border-b border-line align-baseline">
									<th scope="row" class="py-3 pr-4 font-normal max-sm:hidden">
										<span class="block font-semibold">{label}</span><span class="block text-sm text-ink-2">{example}</span>
									</th>
									{#each modes as each (each)}
										{const answer = $derived(classAnswer(all, kind, each))}
										<td class={['px-2.5 py-3 text-sm max-sm:pt-1', each === mode && 'bg-surface']}>
											<Status group="effect" value={answer.effect} label={says[answer.effect]} />
											{#if answer.limit}<span class="block text-ink-2">
													{answer.limit === 1 ? 'once each' : `up to ${answer.limit} times`}
												</span>{/if}
										</td>
									{/each}
								</tr>
							{/each}
						</tbody>
					</table>
					<p class="mt-3 text-sm text-ink-2">
						{#if narrower(all).length}Some tools, hosts or components have their own rule: {listed(narrower(all), 4)}.{/if}
						Limits count for each tool, host and target by themselves, in one incident.
						<a class="link" href={resolve('responder/policy')}>See the rules</a>
					</p>
				{/snippet}
			</Loadable>
		</div>
	</div>
</Section>
