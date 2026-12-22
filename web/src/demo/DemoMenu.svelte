<!-- Switches for developers. Only `npm run demo` has it. -->
<script lang="ts">
	import FlaskConical from '@lucide/svelte/icons/flask-conical';
	import { resolve } from '$app/paths';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Menu } from '#lib/ui/index.ts';

	const post = (path: string) => fetch(`/api/demo/${path}`, { method: 'POST' });
	async function be(id: string) {
		await post(`as/${id}`);
		location.reload();
	}
</script>

<div class="fixed right-3 bottom-3 z-30 max-md:top-2.5 max-md:bottom-auto print:hidden">
	<Menu
		label="Demo"
		items={[
			{ label: 'Be Priya, admin', checked: session.user.id === 'usr_priya', run: () => be('usr_priya') },
			{ label: 'Be Tom, responder', checked: session.user.id === 'usr_tom', run: () => be('usr_tom') },
			{ label: 'Be Mette, viewer', checked: session.user.id === 'usr_mette', run: () => be('usr_mette') },
			'line',
			{ label: 'Lose the server for 15 seconds', run: () => post('cut/15') },
			{ label: 'End the session', run: () => post('as/out') },
			{ label: 'Let every page fail', run: () => post('unreached') },
			{ label: 'Break or mend the config files', run: () => post('config') },
			{
				label: 'Start with an empty install',
				run: () => post('setup').then(() => location.assign(`${resolve('setup')}?token=firstline-demo`))
			},
			{ label: 'Switch off the responder from the command line', run: () => post('responder-off').then(() => location.reload()) },
			{ label: "Forget the responder's setup", run: () => post('new-responder').then(() => location.reload()) },
			{ label: 'Start the story again', run: () => post('reset').then(() => location.reload()) },
			'line',
			{ label: 'Open the kit', href: resolve('kit') }
		]}
	>
		{#snippet trigger(props)}
			<Button {...props} size="small" icon={FlaskConical}>Demo</Button>
		{/snippet}
	</Menu>
</div>
