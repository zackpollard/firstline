<!-- Only for ui.test.ts. -->
<script lang="ts">
	import Field from './Field.svelte';
	import { form } from './form.svelte.ts';
	import Form from './Form.svelte';
	import Input from './Input.svelte';

	interface Props {
		send: (values: { name: string }) => Promise<unknown>;
		ondone?: () => void;
	}
	let { send, ondone }: Props = $props();
	const rota = form({ name: '' }, (values) => send(values));
</script>

<Form of={rota} submit="Add rota" {...ondone && { ondone }}>
	<Field name="name" label="Name" help="Shown wherever this is used."><Input bind:value={rota.values.name} /></Field>
</Form>
