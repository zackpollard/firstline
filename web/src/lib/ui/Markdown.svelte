<!-- Markdown from people or the responder, sanitised. Headings are sized down to fit inside a page. -->
<script lang="ts">
	import { renderMarkdown } from './markdown.ts';

	interface Props {
		text: string;
		class?: string;
	}
	let { text, class: classes = '' }: Props = $props();
	const html = $derived(renderMarkdown(text));
</script>

<div class={['prose max-w-[42rem] min-w-0', classes]}>
	{@html html}
</div>

<style>
	.prose :global {
		> * + * {
			margin-top: 0.75em;
		}
		h1,
		h2,
		h3,
		h4,
		h5,
		h6 {
			margin-top: 1.4em;
			font-size: 1.25rem;
			line-height: 1.2;
		}
		h1 {
			font-size: 1.5rem;
		}
		h4,
		h5,
		h6 {
			font-size: 1.0625rem;
		}
		> :first-child {
			margin-top: 0;
		}
		a {
			text-decoration: underline;
			text-underline-offset: 3px;
			text-decoration-thickness: 1px;
		}
		a:hover {
			text-decoration-thickness: 2px;
		}
		ul {
			list-style: square;
			padding-left: 1.4em;
		}
		ol {
			list-style: decimal;
			padding-left: 1.6em;
		}
		li + li {
			margin-top: 0.25em;
		}
		li::marker {
			color: var(--ink-3);
		}
		code {
			font-family: var(--font-mono);
			font-size: 0.9em;
			background: var(--sunken);
			padding: 0.1em 0.35em;
			border-radius: 2px;
		}
		pre {
			overflow-x: auto;
			background: var(--sunken);
			padding: 0.75rem 0.875rem;
			border-radius: 4px;
			line-height: 1.55;
		}
		pre code {
			padding: 0;
			background: none;
			font-size: 0.8125rem;
		}
		blockquote {
			border-left: 3px solid var(--line-strong);
			padding-left: 0.9em;
			color: var(--ink-2);
		}
		hr {
			border-color: var(--line);
			margin-block: 1.5em;
		}
		table {
			display: block;
			overflow-x: auto;
			border-collapse: collapse;
		}
		th,
		td {
			border-bottom: 1px solid var(--line);
			padding: 0.4em 1.2em 0.4em 0;
			text-align: left;
			vertical-align: top;
		}
	}
</style>
