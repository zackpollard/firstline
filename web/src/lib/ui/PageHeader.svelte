<!--
  The top of a page: its name, what it's for, and its main action. It also sets the browser tab's
  title, and the heading takes focus after navigation. Every page has exactly one.
-->
<script lang="ts">
	import PageTitle from './PageTitle.svelte';
	import SectionHeader, { type HeaderProps } from './SectionHeader.svelte';

	interface Props extends HeaderProps {
		/** The browser tab's title, when it should say more than the heading. */
		tab?: string;
	}
	let { title, tab, ...rest }: Props = $props();
</script>

<PageTitle title={tab ?? title} />
<SectionHeader {title} {...rest} />
