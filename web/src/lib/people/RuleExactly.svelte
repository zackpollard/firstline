<!--
  Exactly what a rule would let run: its tools, where, and what each argument may be, with the blanks set apart.
  It's all from the rule itself, because that's what someone says yes to.
-->
<script lang="ts">
	import type { PolicyRule, RuleBlank } from '#lib/api/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { word } from '#lib/words.ts';
	import { pieces, templates } from './blanks.ts';

	interface Props {
		rule: Pick<PolicyRule, 'tools' | 'runners' | 'components' | 'classes' | 'args'>;
		/** What the blanks in it stand for. */
		blanks: readonly RuleBlank[];
	}
	let { rule, blanks }: Props = $props();

	const hosts = $derived(rule.runners.includes('*') ? 'any host' : listed(rule.runners.map(visible), Infinity));
	const args = $derived(
		// What says the most comes first. The server has them by name.
		Object.entries(rule.args).toSorted(([a], [b]) => Number(b === 'command') - Number(a === 'command'))
	);
	const notGiven = (name: string) =>
		name === 'container' && rule.tools.includes('run_command') ? 'none, so not inside one' : 'not given, or empty';
</script>

<div class="rounded-md bg-sunken p-3.5">
	<p class="font-mono font-semibold wrap-anywhere">
		{rule.tools.map(visible).join(', ')}{#if hosts}<span class="font-normal text-ink-2">{' '}on {hosts}</span>{/if}
	</p>
	{#if args.length || rule.classes.length || rule.components.length}
		<dl
			class="mt-2 grid grid-cols-[minmax(0,auto)_minmax(0,1fr)] gap-x-4 gap-y-1 border-t border-line pt-2 text-sm leading-[1.7]"
		>
			{#each args as [name, pattern] (name)}
				{const values = $derived(templates(pattern))}
				<dt class="font-mono text-ink-2">{visible(name)}</dt>
				<dd class="wrap-anywhere">
					{#if !pattern}<span class="text-ink-2">{notGiven(name)}</span>
					{:else if values}
						{#each values as value, i (i)}
							<span class="block font-mono whitespace-pre-wrap">
								{#if i}<span class="mr-1.5 font-sans text-ink-2">
										or
									</span>{/if}{#each pieces(value) as piece, n (n)}{#if piece.blank}<span
											class="rounded-sm bg-surface px-1 py-px font-semibold"
										>
											{piece.text}
										</span>{:else}{visible(piece.text)}{/if}{/each}
							</span>
						{/each}
					{:else}<span class="text-ink-2">anything that matches</span> <span class="font-mono">{visible(pattern)}</span>{/if}
				</dd>
			{/each}
			{#if rule.classes.length}
				<dt class="text-ink-2">Only while</dt>
				<dd>
					it’s marked “{listed(
						rule.classes.map((kind) => word('toolClass', kind).label),
						Infinity
					)}”
				</dd>
			{/if}
			{#if rule.components.length}
				<dt class="text-ink-2">Only about</dt>
				<dd class="font-mono wrap-anywhere">{rule.components.map(visible).join(', ')}</dd>
			{/if}
		</dl>
	{/if}
</div>
{#if blanks.length}
	<ul class="mt-2 space-y-0.5 text-sm text-ink-2">
		{#each blanks as blank (blank.name)}
			<li><code class="font-mono font-semibold text-ink">{blank.name}</code> is {blank.words}.</li>
		{/each}
	</ul>
{/if}
