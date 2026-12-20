<!-- Who did something, from the API's `actor`: a person by name, the responder, or Firstline itself. -->
<script lang="ts">
	import type { Actor } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { labels } from '#lib/words.ts';

	let { actor }: { actor: Actor } = $props();
</script>

<span>{actor.kind === 'user' && actor.id ? names.user(actor.id) : labels.actor[actor.kind]}</span>
