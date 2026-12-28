import type { ToolSpec } from './db.ts';

type Properties = Record<string, object>;

function schema(properties: Properties, required = Object.keys(properties)) {
	return { type: 'object', properties, required, additionalProperties: false };
}
const text = (description: string) => ({ type: 'string', description });

// Proposals are made by the responder, never through the manual tool form.
export const proposalTool = { name: 'propose_change', class: 'write', targetArg: 'repository' } as const;

export const platformTools: ToolSpec[] = [
	{
		name: 'mark_practice',
		class: 'platform',
		description: 'Record that this incident is a test or a drill, once a person on the team has said so here.',
		schema: schema({ said: text('What they wrote, word for word') })
	},
	{
		name: 'post_update',
		class: 'platform',
		description: 'Post a public update on the incident.',
		schema: schema({ body: text('Plain language, for people who use the service') })
	},
	{
		name: 'set_status',
		class: 'platform',
		description: 'Move the incident to another status.',
		schema: schema({ status: { type: 'string', enum: ['investigating', 'identified', 'monitoring', 'resolved'] } })
	},
	{
		name: 'set_component_status',
		class: 'platform',
		description: 'Say what the incident does to a component.',
		schema: schema({ component: text('Slug'), impact: { type: 'string', enum: ['none', 'degraded', 'outage'] } })
	},
	{
		name: 'ask_human',
		class: 'platform',
		description: 'Ask a question. The answer arrives as a message.',
		schema: schema({ question: text('One question'), options: { type: 'array', items: { type: 'string' } } }, ['question'])
	},
	{
		name: 'page_human',
		class: 'platform',
		description: 'Page whoever is on call.',
		schema: schema({ text: text('Why a person is needed'), urgent: { type: 'boolean' } }, ['text'])
	},
	{
		name: 'search_incidents',
		class: 'platform',
		description: 'Find similar incidents from the past.',
		schema: schema({ query: text('Words to look for') })
	}
];

/** What a runner says about the addresses it sends named requests to. */
export const sendsTo = (...requests: string[]): ToolSpec => ({
	name: 'http_request',
	class: 'platform',
	description: 'Send named requests from this host.',
	schema: { type: 'object' },
	commandSecrets: true,
	requests
});

/** What a runner says when its file lets the responder ask for whatever isn't listed in it. */
export const asksForTheRest = (lists: NonNullable<ToolSpec['lists']>): ToolSpec => ({
	name: 'ask_for_the_rest',
	class: 'platform',
	description: "Ask a person about anything this host doesn't list.",
	schema: { type: 'object' },
	lists,
	scriptRevision: '5d'.repeat(32)
});

export const runnerTools: ToolSpec[] = [
	{
		name: 'run_command',
		class: 'dangerous',
		commandContainers: ['app-*'],
		commandUid: '1000',
		commandSecrets: true,
		description: 'Run one approved script with /bin/sh.',
		schema: schema(
			{ command: text('Script'), container: text('Container'), expected: text('Expected result'), seconds: { type: 'integer' } },
			['command', 'expected', 'seconds']
		)
	},
	{
		name: 'docker_network_connect',
		commandNetworks: ['edge'],
		class: 'write',
		description: 'Connect a listed container to a permitted network. A person approves each connection.',
		schema: schema({
			container: text('Container name'),
			containerId: text('Container ID'),
			image: text('Image ID'),
			network: text('Network name'),
			expected: text('Expected result')
		})
	},
	{ name: 'docker_ps', class: 'read', description: 'List containers and their state.', schema: schema({}) },
	{
		name: 'docker_logs',
		class: 'read',
		description: "Read the end of a container's log.",
		schema: schema({ container: text('Name'), lines: { type: 'integer', minimum: 1, maximum: 2000 } }, ['container']),
		targetArg: 'container'
	},
	{
		name: 'docker_inspect',
		class: 'read',
		description: 'Show how a container is configured, without secret values.',
		schema: schema({ container: text('Name') }),
		targetArg: 'container'
	},
	{
		name: 'docker_restart',
		class: 'operate',
		description: 'Restart one container.',
		schema: schema({ container: text('Name') }),
		targetArg: 'container'
	},
	{
		name: 'compose_up',
		class: 'write',
		description: 'Bring a Compose project up to date with its files.',
		schema: schema({ project: text('Name') }),
		targetArg: 'project'
	},
	{
		name: 'http_check',
		class: 'read',
		description: 'Request an address from the host.',
		schema: schema({ url: { type: 'string', format: 'uri' } }),
		targetArg: 'url'
	},
	{
		name: 'journal',
		class: 'read',
		description: "Read a systemd unit's log.",
		schema: schema({ unit: text('Name'), since: text('Such as "10 min ago"') }, ['unit']),
		targetArg: 'unit'
	},
	{
		name: 'zfs_status',
		class: 'read',
		description: 'Show pools, datasets, quotas and snapshots.',
		schema: schema({ dataset: text('Name') }, []),
		targetArg: 'dataset'
	},
	{
		name: 'read_file',
		class: 'read',
		description: 'Read a file beneath an allowed path.',
		schema: schema({ path: text('Absolute path') }),
		targetArg: 'path'
	}
];

export const runbackup: ToolSpec = {
	name: 'script_rerun-backup',
	class: 'operate',
	description: "Host owner's description: Run a backup and verify the archive before reporting success.",
	schema: schema(
		{
			scope: { type: 'string', enum: ['documents', 'photos'], description: 'Which files to back up' },
			label: text('Archive label')
		},
		['scope']
	),
	scriptTimeoutMs: 900_000
};

export const storageTools: ToolSpec[] = [
	{ name: 'storage__list_datasets', class: 'read', description: 'List datasets with their quota and use.', schema: schema({}) },
	{
		name: 'storage__set_quota',
		class: 'write',
		description: "Change a dataset's quota.",
		schema: schema({ dataset: text('Name'), quota: text('Such as 60G') }),
		targetArg: 'dataset'
	},
	{
		name: 'storage__delete_snapshot',
		class: 'write',
		description: 'Delete a snapshot for good.',
		schema: schema({ snapshot: text('Name') }),
		targetArg: 'snapshot'
	}
];

export const tool = (name: string): ToolSpec => {
	const found = [...platformTools, ...runnerTools, runbackup, ...storageTools].find((t) => t.name === name);
	if (!found) throw new Error(`The demo has no tool called ${name}`);
	return found;
};
