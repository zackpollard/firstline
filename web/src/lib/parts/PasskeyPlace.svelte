<!-- Why passkeys can't be used at this address or in this browser, or may not work. Nothing when nothing's known to be in the way. -->
<script lang="ts">
	import { doubt, missing } from '#lib/passkeys.ts';
	import { CopyButton } from '#lib/ui/index.ts';

	let { address, class: classes = '' }: { address: string; class?: string } = $props();

	const why = $derived(missing(address));
	const doubted = doubt();
	const here = location.origin;
	/** HTTPS and a name, which is all it takes. Then only the setting is wrong. */
	const fits = location.protocol === 'https:' && !/^[\d.]+$|^\[/.test(location.hostname);
	const guide = 'https://github.com/zackpollard/firstline/blob/main/docs/configuration.md#passkeys';
</script>

{#snippet app()}
	This looks like a chat app's own browser. Open this page in yours.
	<CopyButton text={location.href} label="Copy the address" class="align-middle" />
{/snippet}

{#if why === 'address'}
	<p class={classes}>
		{#if address.startsWith('https:')}
			Passkeys only work at
			<a class="link break-all" href={address + location.pathname + location.search + location.hash}>{address}</a>.
		{:else if fits}
			Passkeys work once <code>FIRSTLINE_PUBLIC_URL</code> is set to <span class="break-all">{here}</span>, where you are now.
			<a class="link" href={guide}>What passkeys need</a>
		{:else}
			Passkeys need an https address with a name, such as https://firstline.example.com. You're at
			<span class="break-all">{here}</span>. <a class="link" href={guide}>How to get one</a>
		{/if}
	</p>
{:else if why === 'app'}
	<p class={classes}>{@render app()}</p>
{:else if why === 'browser'}
	<p class={classes}>This browser can't use passkeys. Another one can.</p>
{:else}
	{#await doubted then what}
		{#if what === 'app'}<p class={classes}>{@render app()}</p>
		{:else if what}<p class={classes}>This browser may not be able to use a passkey.</p>{/if}
	{/await}
{/if}
