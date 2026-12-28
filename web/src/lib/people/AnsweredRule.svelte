<!-- A suggested rule that nobody can answer any more: what came of it, and the rest when it's opened. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { SuggestedRule } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { Status } from '#lib/ui/index.ts';
	import SuggestedRuleFacts from './SuggestedRuleFacts.svelte';
	import { whatCameOf } from './suggestions.ts';

	let { suggestion, inIncident = false }: { suggestion: SuggestedRule; inIncident?: boolean } = $props();
	let open = $state(false);
</script>

<details bind:open>
	<summary class="py-2.5">
		<Status group="suggestionState" value={suggestion.state} />
		<span class="ml-1.5 font-semibold wrap-anywhere">{visible(suggestion.rule.name)}</span>
		<span class="block text-ink-2 wrap-anywhere">
			{visible(whatCameOf(suggestion, names.user))}
		</span>
	</summary>
	{#if open}
		<div class="pb-5">
			{#if !inIncident || suggestion.client}<p class="mb-1 text-sm text-ink-2 wrap-anywhere">
					Suggested{#if suggestion.client}{' '}by the connected agent “{visible(suggestion.client)}”{/if}{#if !inIncident}{' '}in
						<a href={resolve(`incidents/${suggestion.incidentNumber}`)} class="link figures">#{suggestion.incidentNumber}</a>{/if}
				</p>{/if}
			<p class="mb-3 font-semibold wrap-anywhere">{visible(suggestion.words)}</p>
			<SuggestedRuleFacts {suggestion} />
		</div>
	{/if}
</details>
