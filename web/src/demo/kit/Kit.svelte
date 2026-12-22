<!-- Every part of the kit in every state, at /app/kit while developing. Look here before building something. -->
<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import RotateCw from '@lucide/svelte/icons/rotate-cw';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { ApiError, type Component, type Runner } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import {
		Button,
		Checkbox,
		Choice,
		CodeBlock,
		confirm,
		Dialog,
		DurationInput,
		Elapsed,
		Empty,
		Facts,
		Field,
		Form,
		form,
		IconButton,
		Input,
		invalid,
		Loadable,
		LogBlock,
		Managed,
		Markdown,
		Menu,
		Notice,
		PageHeader,
		PairsInput,
		PasswordInput,
		Person,
		Picker,
		Problem,
		SearchInput,
		SecretOnce,
		Section,
		Select,
		Sheet,
		Skeleton,
		Status,
		Switch,
		Table,
		Tabs,
		TagInput,
		Textarea,
		Time,
		TimezoneSelect,
		Tip,
		toast,
		Who
	} from '#lib/ui/index.ts';
	import { options, words, type WordGroup } from '#lib/words.ts';
	import Swatches from './Swatches.svelte';

	// Built here, because the compiler warns about direction characters in source, as it should.
	const hidden = `rm -rf ${String.fromCodePoint(0x202e)}/tmp${String.fromCodePoint(0x202c)} # not what it looks like`;

	const groups = Object.keys(words) as WordGroup[];
	const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
	const now = Date.now();

	let dialog = $state(false);
	let sheet = $state(false);
	let tab = $state<'open' | 'resolved'>('open');
	let search = $state('');
	let live = $state(true);

	const rota = form(
		{
			...{
				name: '',
				slug: 'Not A Slug',
				severity: 'major' as 'minor' | 'major' | 'critical',
				mode: 'assist',
				grace: 90 as number | null
			},
			...{
				timezone: 'Europe/London',
				password: '',
				components: ['cmp_photos', 'cmp_mail'],
				runner: 'run_atlas' as string | null
			},
			...{ globs: ['docker_*'], args: { quota: '[1-9][0-9]G' }, about: '', critical: false }
		},
		async (values) => {
			await wait(600);
			if (!values.name) throw invalid('name', 'Fill this in.');
			throw new ApiError(422, '2 things need fixing first.', {
				slug: 'Use lowercase letters, digits and dashes.',
				startsAt: 'Has to be before the end.'
			});
		}
	);

	const log = Array.from(
		{ length: 40 },
		(_, i) =>
			`03:12:${String(i).padStart(2, '0')} photos-db | ${i === 37 ? 'FATAL: could not write to file "pg_wal/xlogtemp.29": No space left on device' : `checkpoint ${4100 + i} complete`}`
	).join('\n');
</script>

{#snippet name(r: Runner)}{r.name}{/snippet}
{#snippet state(r: Runner)}{r.online ? 'Connected' : 'Offline'}{/snippet}
{#snippet seen(r: Runner)}{#if r.lastSeenAt}<Time at={r.lastSeenAt} />{/if}{/snippet}
{#snippet tools(r: Runner)}{r.tools.length}{/snippet}
{#snippet componentName(c: Component)}{c.name}{/snippet}
{#snippet componentState(c: Component)}<Status group="componentStatus" value={c.status} />{/snippet}
{#snippet more(r: Runner)}
	<Menu
		label="More for {r.name}"
		items={[
			{ label: 'Rename', icon: Pencil, blocked: r.online ? false : 'It has to be connected' },
			'line',
			{
				label: 'Revoke',
				icon: Trash2,
				danger: true,
				needs: 'admin',
				run: () =>
					confirm({
						title: `Revoke the runner on ${r.name}?`,
						body: "It's cut off for good. To use this host again, enrol it as a new runner.",
						action: 'Revoke runner',
						danger: true,
						run: () => wait(800)
					})
			}
		]}
	/>
{/snippet}

{#snippet running()}<Elapsed since={new Date(now - 724_000)} />{/snippet}
{#snippet opened()}<Time at={new Date(now - 240_000)} />, at <Time at={new Date(now - 240_000)} as="clock" />{/snippet}
{#snippet expires()}<Time at={new Date(now + 41 * 60_000)} />{/snippet}
{#snippet starts()}<Time at={new Date(now + 86_400_000)} as="full" />{/snippet}
{#snippet owner()}<Person id="usr_tom" />{/snippet}
{#snippet who()}<Who actor={{ kind: 'system' }} />, then <Who actor={{ kind: 'user', id: 'usr_tom' }} />{/snippet}
{#snippet mode()}<Tip text="It looks and suggests. Every action asks first.">Observe</Tip>{/snippet}

<PageHeader title="The kit" lede="Every component, in both themes. Copy from src/demo/kit/Kit.svelte.">
	{#snippet actions()}
		<Button icon={RotateCw} onclick={() => wait(1200)}>Wait a second</Button>
		<Button look="primary" icon={Plus}>Open an incident</Button>
	{/snippet}
</PageHeader>

<div class="grid grid-cols-1 gap-x-12 gap-y-12 xl:grid-cols-2">
	<Section title="Colour and type" class="xl:col-span-2"><Swatches /></Section>

	<Section
		title="Status words"
		help="A shape, a colour and a word, always together. The shapes alone tell them apart."
		class="xl:col-span-2"
	>
		<div class="grid gap-x-10 gap-y-6 sm:grid-cols-2 lg:grid-cols-4">
			{#each groups as group (group)}
				<div>
					<h3 class="mb-1.5 font-mono! text-sm font-normal! text-ink-2">{group}</h3>
					<ul class="space-y-1">
						{#each Object.keys(words[group]) as value (value)}
							<li><Status {group} value={value as never} /></li>
						{/each}
					</ul>
				</div>
			{/each}
		</div>
		<p class="mt-6 flex flex-wrap items-center gap-3">
			<Status group="severity" value="critical" look="chip" /><Status
				group="componentStatus"
				value="degraded"
				look="chip"
			/><Status group="incidentStatus" value="monitoring" look="chip" />
			<Status group="componentStatus" value="operational" look="chip" /><Status
				group="toolClass"
				value="read"
				look="glyph"
			/><Status group="checkState" value="unknown" look="glyph" />
		</p>
	</Section>

	<Section title="Buttons">
		<div class="flex flex-wrap items-center gap-2.5">
			<Button look="primary">Save changes</Button><Button>Run it now</Button><Button look="quiet">Cancel</Button><Button
				look="danger"
			>
				Delete rota
			</Button><Button look="call">Approve</Button>
		</div>
		<div class="mt-3 flex flex-wrap items-center gap-2.5">
			<Button size="small" icon={Pencil}>Edit</Button><Button busy>Saving</Button><Button blocked="The runner is offline">
				Restart
			</Button><Button disabled>Disabled</Button>
			<IconButton icon={RotateCw} label="Load again" /><IconButton icon={Trash2} label="Delete" look="plain" />
			<Menu
				label="More"
				items={[
					{ label: 'Edit', icon: Pencil },
					{ label: 'Delete', icon: Trash2, danger: true }
				]}
			/>
		</div>
		<p class="mt-3 max-w-prose text-ink-2">
			Orange is only for what Firstline needs from a person. Everything else that matters most is solid ink.
		</p>
	</Section>

	<Section title="Dialogs and messages">
		<div class="flex flex-wrap gap-2.5">
			<Button onclick={() => void (dialog = true)}>Dialog</Button>
			<Button onclick={() => void (sheet = true)}>Sheet</Button>
			<Button
				onclick={() =>
					confirm({
						title: 'Delete the rota Primary?',
						effects: ['The first escalation step will have nobody to page.', "Cover that's planned for it is deleted too."],
						action: 'Delete rota',
						danger: true,
						run: () => wait(900)
					})}
			>
				Confirm
			</Button>
			<Button
				onclick={() =>
					confirm({
						title: 'Publish the page now?',
						action: 'Publish',
						run: async () => {
							await wait(500);
							throw new ApiError(502, 'The storage server answered 403.');
						}
					})}
			>
				Confirm that fails
			</Button>
			<Button onclick={() => toast.ok('Rota saved.', { label: 'Undo', run: () => toast.ok('Put back.') })}>Toast</Button>
			<Button
				onclick={async () => {
					await wait(300);
					throw new ApiError(409, 'It changed since you loaded it.');
				}}
			>
				Action that fails
			</Button>
		</div>
		<div class="mt-5 space-y-3">
			<Notice title="Vega has been offline for 2 days">
				Its checks still run, but the responder can't look at anything there.
			</Notice>
			<Notice tone="bad">The last publish failed: access denied.</Notice>
			<Notice tone="warn">New installs start in observe mode.</Notice>
			<Managed look="notice" />
		</div>
	</Section>

	<Section title="Form" class="xl:col-span-2" help="Submit it to see errors from the server land on their fields.">
		<Form of={rota} submit="Save" oncancel={() => toast.ok('Nothing changed.')}>
			<div class="grid grid-cols-1 items-start gap-x-10 gap-y-5 lg:grid-cols-2">
				<Field name="name" label="Name" help="Shown wherever this is used."><Input bind:value={rota.values.name} /></Field>
				<Field name="slug" label="Slug"><Input mono bind:value={rota.values.slug} /></Field>
				<Field name="severity" label="From severity">
					<Select bind:value={rota.values.severity} options={options('severity')} />
				</Field>
				<Field name="grace" label="Grace" help="How long something has to be wrong before it counts.">
					<DurationInput bind:value={rota.values.grace} />
				</Field>
				<Field name="mode" label="Mode" group><Choice bind:value={rota.values.mode} options={options('mode')} /></Field>
				<div class="space-y-5">
					<Field name="runner" label="Host" optional>
						<Picker
							bind:value={rota.values.runner}
							options={(shared.runners.data ?? []).map((r) => ({
								value: r.id,
								label: r.name,
								help: r.online ? 'Connected' : 'Offline'
							}))}
						/>
					</Field>
					<Field name="components" label="Components">
						<Picker
							multiple
							bind:value={rota.values.components}
							options={(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name }))}
						/>
					</Field>
				</div>
				<Field name="globs" label="Tools" help="Patterns such as docker_*. Press Enter after each.">
					<TagInput bind:value={rota.values.globs} />
				</Field>
				<Field name="args" label="Arguments" group>
					<PairsInput bind:value={rota.values.args} names={['Argument', 'Pattern']} />
				</Field>
				<Field name="password" label="Password"><PasswordInput bind:value={rota.values.password} autocomplete="off" /></Field>
				<Field name="timezone" label="Time zone"><TimezoneSelect bind:value={rota.values.timezone} /></Field>
				<Field name="about" label="Notes" optional class="lg:col-span-2"><Textarea bind:value={rota.values.about} /></Field>
				<Checkbox
					bind:checked={rota.values.critical}
					label="This is critical"
					help="An outage here is always a critical incident."
				/>
				<Switch bind:checked={live} label="Enabled" help="Saves as soon as you change it." onchange={() => wait(500)} />
			</div>
		</Form>
	</Section>

	<Section title="Runners" count={shared.runners.data?.length} class="xl:col-span-2">
		{#snippet actions()}<SearchInput bind:value={search} label="Filter runners" pause={0} class="w-56" />{/snippet}
		<Loadable from={shared.runners}>
			{#snippet children(list)}
				<Table
					label="Runners"
					rows={list.filter((r) => r.name.includes(search))}
					key={(r) => r.id}
					dimmed={(r) => !r.online}
					actions={more}
					columns={[
						{ label: 'Name', cell: name, sort: (r) => r.name, class: 'font-semibold' },
						{ label: 'State', cell: state, sort: (r) => Number(r.online) },
						{ label: 'Last seen', cell: seen, sort: (r) => r.lastSeenAt ?? '' },
						{ label: 'Tools', cell: tools, sort: (r) => r.tools.length, align: 'end' }
					]}
				/>
			{/snippet}
		</Loadable>
	</Section>

	<Section title="A table with groups" class="xl:col-span-2">
		<Loadable from={shared.components}>
			{#snippet children(list)}
				<Table
					label="Components by weight"
					rows={list.slice(0, 8).toSorted((a, b) => Number(b.critical) - Number(a.critical))}
					key={(c) => c.id}
					group={(c) => (c.critical ? 'Critical' : 'Not critical')}
					columns={[
						{ label: 'Name', cell: componentName, sort: (c) => c.name },
						{ label: 'State', cell: componentState, sort: (c) => c.status }
					]}
				/>
			{/snippet}
		</Loadable>
	</Section>

	<Section title="Tabs">
		<Tabs
			bind:value={tab}
			label="Incidents"
			tabs={[
				{ value: 'open', label: 'Open', count: 2 },
				{ value: 'resolved', label: 'Resolved', count: 11 }
			]}
		>
			{#snippet children(open)}<p>The {open} ones.</p>{/snippet}
		</Tabs>
	</Section>

	<Section title="Facts, people and times">
		<Facts
			facts={[
				{ label: 'Opened', value: opened },
				{ label: 'Running for', value: running },
				{ label: 'Expires', value: expires },
				{ label: 'Starts', value: starts },
				{ label: 'Owner', value: owner },
				{ label: 'Opened by', value: who },
				{ label: 'Mode', value: mode }
			]}
		/>
	</Section>

	<Section title="Code and logs" class="xl:col-span-2">
		<div class="grid grid-cols-1 gap-5 lg:grid-cols-2">
			<LogBlock text={log} label="Output of docker_logs on atlas" lines={6} />
			<div class="space-y-5">
				<CodeBlock
					label="Start the runner"
					title
					code={'docker run -d --name firstline-runner \\\n  -e FIRSTLINE_RUNNER_URL=https://firstline.example.com \\\n  ghcr.io/zackpollard/firstline runner'}
				/>
				<CodeBlock label="Hidden characters" title code={hidden} copy={false} />
			</div>
			<SecretOnce
				label="The webhook address for Kuma"
				secret="https://firstline.example.com/ingest/in_8f3kq0v2c1"
				help="In Kuma, add a notification of type Webhook with this address."
			/>
			<Markdown
				text={'The pool has **6.9 TB** free, but `tank/apps/photos-db` is full.\n\n1. Raise the quota.\n2. Or delete [old snapshots](https://example.com/snapshots).\n\n> No space left on device\n\n| Dataset | Used |\n| --- | --- |\n| photos-db | 40 GB |\n\n<img src=x onerror=alert(1)>'}
			/>
		</div>
	</Section>

	<Section title="Nothing here">
		<Empty title="No rotas yet">
			A rota shares paging between people, a week at a time.{#snippet actions()}<Button icon={Plus}>Add a rota</Button>{/snippet}
		</Empty>
		<Empty title="No open incidents" tone="ok" />
	</Section>
	<Section title="Loading and failing">
		<Skeleton rows={3} />
		<Problem error={new ApiError(500, 'Something went wrong; the server log has the details.')} retry={() => wait(500)} />
	</Section>
</div>

<Dialog bind:open={dialog} title="Add a rota" description="People take turns, a fixed number of days at a time.">
	<p>A form goes here.</p>
	<div class="mt-6"><Button look="primary" onclick={() => void (dialog = false)}>Add rota</Button></div>
</Dialog>
<Sheet bind:open={sheet} title="Nightly backup of atlas"><p>Details beside the page.</p></Sheet>
