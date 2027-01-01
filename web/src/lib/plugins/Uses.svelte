<!-- Before a file with code is installed: what's set up here with its kinds already, and whether the code can run. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { listed, visible } from '#lib/format.ts';
	import { Notice, Time } from '#lib/ui/index.ts';
	import { capital, spokenUses, stepOf, type Looked } from './plugins.ts';

	let { look }: { look: Looked } = $props();

	const gone = $derived(look.uses.filter((use) => use.gone));
	const again = $derived(look.uses.filter((use) => use.again && !use.gone));
	const back = $derived(look.uses.filter((use) => !use.again && !use.gone));
	const them = (uses: readonly unknown[]) => (uses.length > 1 ? 'them' : 'it');
</script>

{#if look.cannotRun}
	<Notice tone="bad" title="Its code can't run here">
		{visible(look.cannotRun)} It's on <a class="link" href={resolve('settings/plugins')}>the page with your plugins</a>.
	</Notice>
{/if}
{#if gone.length}
	<Notice tone="warn" title="This version takes something away that you use">
		{visible(`It doesn't add what ${listed(spokenUses(gone), 20)} ${gone.length > 1 ? 'need' : 'needs'}.`)} Connect another one in
		{gone.length > 1 ? 'their' : 'its'} place first, or stay with the version you have.
	</Notice>
{/if}
{#if stepOf(look) === 'install' && look.earlier && back.length}
	{#if look.earlier.same}
		<Notice title="You've had this very file before">
			{look.earlier.version} was removed <Time at={look.earlier.at} />. {visible(capital(listed(spokenUses(back), 20)))}
			{back.length > 1 ? 'are' : 'is'} still set up and {back.length > 1 ? 'work' : 'works'} again once it's installed.
		</Notice>
	{:else}
		<Notice tone="warn" title="You've had a plugin with this ID before">
			{look.earlier.version} was removed <Time at={look.earlier.at} />. {visible(capital(listed(spokenUses(back), 20)))}
			{back.length > 1 ? 'are' : 'is'} still set up, and would go on with this file. After you install it, press Test login for {them(
				back
			)} under Settings &gt; Secrets.
		</Notice>
	{/if}
{/if}
{#if stepOf(look) === 'update' && look.doubts.length && back.length}
	<Notice tone="warn" title="It gets to use a login that you saved">
		{visible(capital(listed(spokenUses(back), 20)))}
		{back.length > 1 ? 'go on with this file, with the logins they have' : 'goes on with this file, with the login it has'}.
	</Notice>
{/if}
{#if again.length}
	<Notice tone="warn" title="A login has to be entered again">
		{visible(`What you entered for ${listed(spokenUses(again), 20)} was for another file, so this one doesn't get it.`)} After you install
		this, enter {them(again)} again under Settings &gt; Secrets.
	</Notice>
{/if}
