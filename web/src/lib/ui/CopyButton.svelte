<script lang="ts">
	import Check from '@lucide/svelte/icons/check';
	import Copy from '@lucide/svelte/icons/copy';
	import IconButton from './IconButton.svelte';

	interface Props {
		text: string;
		/** What gets copied: "Copy the address". */
		label?: string;
		class?: string;
	}
	let { text, label = 'Copy', class: classes = '' }: Props = $props();
	let copied = $state(false);

	async function copy() {
		try {
			await navigator.clipboard.writeText(text);
		} catch {
			copyTheOldWay(); // The clipboard API needs HTTPS, and homelabs often run without it.
		}
		copied = true;
		setTimeout(() => (copied = false), 2_000);
	}

	function copyTheOldWay() {
		const area = document.createElement('textarea');
		area.value = text;
		area.style.position = 'fixed';
		area.style.opacity = '0';
		document.body.append(area);
		area.select();
		const worked = document.execCommand('copy');
		area.remove();
		if (!worked) throw new Error("This browser wouldn't copy it. Select the text and copy it yourself.");
	}
</script>

<IconButton size="small" icon={copied ? Check : Copy} label={copied ? 'Copied' : label} onclick={copy} class={classes} />
<span class="sr-only" role="status">{copied ? 'Copied' : ''}</span>
