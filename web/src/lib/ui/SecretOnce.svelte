<!-- A token or address that the server shows once, with a warning that says so. -->
<script lang="ts">
	import CodeBlock from './CodeBlock.svelte';
	import Notice from './Notice.svelte';

	interface Props {
		secret: string;
		/** What it is: "The webhook address for Kuma". */
		label: string;
		/** Where it goes next. */
		help?: string;
	}
	let { secret, label, help }: Props = $props();
</script>

<div class="flex flex-col gap-4">
	{#if help}<p>{help}</p>{/if}
	<CodeBlock code={secret} {label} title wrap />
	<Notice tone="warn">Copy it now. Firstline won't show it again.</Notice>
</div>
