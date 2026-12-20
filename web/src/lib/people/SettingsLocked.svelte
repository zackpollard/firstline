<!-- Tells people who can't change the settings on a page why its forms are off: config files own them, or their role. -->
<script lang="ts">
	import { session } from '#lib/session.svelte.ts';
	import { Managed, Notice } from '#lib/ui/index.ts';
	import { fromFiles, type SettingsSection } from './settings.ts';

	let { section, class: classes = 'mb-8' }: { section: SettingsSection; class?: string } = $props();
</script>

{#if fromFiles(section)}
	<div class={classes}>
		<Managed look="notice">
			These settings come from your config files, under <code class="font-mono text-sm">settings.{section}</code>. Change them
			there, and they show up here.
		</Managed>
	</div>
{:else if !session.can('admin')}
	<Notice tone="idle" class={classes}>You can look at these settings. Only an admin can change them.</Notice>
{/if}
