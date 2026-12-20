<script lang="ts">
	import { Choice, Dialog, Field, Form, form } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const now = room.mine ? 'me' : room.incident.ownerKind === 'agent' ? 'agent' : 'none';

	const edit = form({ owner: (now === 'me' ? 'agent' : 'me') as 'me' | 'agent' | 'none' }, ({ owner }) => room.setOwner(owner));
	const action = $derived({ me: 'Take it', agent: 'Give it to the responder', none: 'Let go of it' }[edit.values.owner]);
</script>

<Dialog open title="Who has it?" description="{room.owner} {room.mine ? 'have' : 'has'} it now." {onclose}>
	<Form of={edit} submit={action} ondone={onclose} oncancel={onclose}>
		<Field name="owner" label="From now on" group>
			<Choice
				bind:value={edit.values.owner}
				options={[
					{
						value: 'me',
						label: 'Me',
						help: "The responder helps when you ask, and needs a yes before it changes anything. The incident won't resolve by itself."
					},
					{
						value: 'agent',
						label: 'The responder',
						help: 'It does what your rules allow, and asks about the rest.'
					},
					{ value: 'none', label: 'Nobody', help: 'The responder can still work on it. It only says that no person does.' }
				]}
			/>
		</Field>
	</Form>
</Dialog>
