<script lang="ts">
	import { api, call } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import ChannelList from '#lib/people/ChannelList.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { Button, PageHeader, Section } from '#lib/ui/index.ts';
	import HoursForm from './HoursForm.svelte';
	import NameForm from './NameForm.svelte';
	import Passkeys from './Passkeys.svelte';
	import Sessions from './Sessions.svelte';
	import SignIn from './SignIn.svelte';

	const sessions = resource((signal) => call(api.GET('/api/v1/me/sessions', { signal })));
	const user = $derived(session.user);
</script>

<PageHeader title={user.name} tab="Profile" lede="Who you are to Firstline, when it may page you, and how.">
	{#snippet actions()}<Button onclick={() => session.signOut()}>Sign out</Button>{/snippet}
</PageHeader>

<div class="grid grid-cols-1 gap-x-12 gap-y-10 xl:grid-cols-2">
	<Section title="Your hours" help="Urgent pages ignore these and reach you at any time."><HoursForm {user} /></Section>
	<Section title="How you're reached" help="A page goes to all of these at once. Acknowledging in one place stops the rest.">
		<ChannelList userId={user.id} self />
	</Section>
	<div class="space-y-10">
		<Section title="You"><NameForm {user} /></Section>
		<Section title="Signing in"><SignIn {user} onchanged={() => sessions.refresh()} /></Section>
		<div id="passkeys">
			<Section title="Passkeys" help="Sign in with your face, your fingerprint or a PIN instead of a password.">
				<Passkeys {user} onchanged={() => sessions.refresh()} />
			</Section>
		</div>
	</div>
	<Section title="Where you're signed in" help="Sign out any you don't recognise, then change your password.">
		<Sessions {sessions} />
	</Section>
</div>
