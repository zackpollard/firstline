<script lang="ts">
	import { commandUnderway } from '#lib/room/incident.ts';
	import { Choice, Dialog, Field, Form, form } from '#lib/ui/index.ts';
	import { TAKING_STOPS, useRoom } from './room.svelte.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const now = room.mine ? 'me' : room.incident.ownerKind === 'agent' ? 'agent' : 'none';

	const stops = $derived(commandUnderway(room.room.toolCalls) ? ` ${TAKING_STOPS}` : '');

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
						help: `The responder helps when you ask, and needs a yes before it changes anything. It can't run its own scripts or connect networks until you hand it back. The incident won't resolve by itself.${stops}`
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
