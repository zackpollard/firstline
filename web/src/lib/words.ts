import type {
	Actor,
	ApiToken,
	Check,
	Component,
	Incident,
	IncidentComponent,
	Maintenance,
	MonitorRun,
	Page,
	PageDelivery,
	PageReason,
	PolicyRule,
	Question,
	RepositoryChange,
	Run,
	SuggestedRule,
	TimelineEntry,
	ToolCall,
	User
} from './api/index.ts';

/** Colour families. They never stand alone: every one comes with a shape or a word. */
export type Tone = 'ok' | 'warn' | 'bad' | 'work' | 'idle' | 'call';

/**
 * Status shapes. The first four borrow from road signs, so they differ in outline as well as
 * colour: a disc, a triangle, an octagon and a diamond. The `step` shapes fill up like a dial.
 */
export type Shape =
	| 'ok'
	| 'warn'
	| 'stop'
	| 'works'
	| 'unknown'
	| 'step0'
	| 'step1'
	| 'step2'
	| 'step3'
	| 'bars1'
	| 'bars2'
	| 'bars3'
	| 'live'
	| 'hold'
	| 'cross'
	| 'dash'
	| 'flag';

export interface Word {
	label: string;
	tone: Tone;
	shape: Shape;
	/** One sentence for tooltips, legends and the options of a select. */
	means: string;
}

/**
 * The words for every status in the API. The types come from the API too, so a status added
 * there fails the type check here until someone has decided what to call it.
 */
export const words = {
	componentStatus: {
		operational: { label: 'Operational', tone: 'ok', shape: 'ok', means: 'Working as it should.' },
		degraded: { label: 'Degraded', tone: 'warn', shape: 'warn', means: 'Up, but slow or partly broken.' },
		outage: { label: 'Outage', tone: 'bad', shape: 'stop', means: "Down. People can't use it." },
		maintenance: { label: 'Maintenance', tone: 'work', shape: 'works', means: 'Planned work is under way.' }
	} satisfies Record<Component['status'], Word>,

	impact: {
		none: { label: 'No impact', tone: 'idle', shape: 'dash', means: "Doesn't change the component's status." },
		degraded: { label: 'Degraded', tone: 'warn', shape: 'warn', means: 'Makes the component degraded.' },
		outage: { label: 'Outage', tone: 'bad', shape: 'stop', means: 'Takes the component down.' }
	} satisfies Record<IncidentComponent['impact'], Word>,

	severity: {
		minor: { label: 'Minor', tone: 'idle', shape: 'bars1', means: 'Worth fixing, but it can wait for the morning.' },
		major: { label: 'Major', tone: 'warn', shape: 'bars2', means: 'Something people use is down.' },
		critical: { label: 'Critical', tone: 'bad', shape: 'bars3', means: 'Something that matters most is down, or a lot is.' }
	} satisfies Record<Incident['severity'], Word>,

	incidentStatus: {
		triggered: { label: 'Triggered', tone: 'warn', shape: 'step0', means: 'It just opened and nobody has looked yet.' },
		investigating: { label: 'Investigating', tone: 'work', shape: 'step1', means: 'Someone is finding out what is wrong.' },
		identified: { label: 'Identified', tone: 'work', shape: 'step2', means: 'The cause is known and a fix is on the way.' },
		monitoring: { label: 'Monitoring', tone: 'work', shape: 'step3', means: 'It looks fixed. Watching that it stays that way.' },
		resolved: { label: 'Resolved', tone: 'ok', shape: 'ok', means: 'Over.' }
	} satisfies Record<Incident['status'], Word>,

	runStatus: {
		queued: { label: 'Queued', tone: 'idle', shape: 'step0', means: 'Waiting for another incident to finish.' },
		working: { label: 'Working', tone: 'work', shape: 'live', means: 'The responder is on it now.' },
		waiting: { label: 'Waiting', tone: 'idle', shape: 'hold', means: 'Nothing to do until something changes.' },
		handed_over: { label: 'Handed over', tone: 'warn', shape: 'flag', means: 'The responder stopped and paged a person.' },
		done: { label: 'Done', tone: 'ok', shape: 'ok', means: 'The responder finished.' },
		stopped: { label: 'Stopped', tone: 'idle', shape: 'cross', means: 'A person took the responder off it.' }
	} satisfies Record<Run['status'], Word>,

	changeState: {
		waiting: { label: 'Waiting', tone: 'idle', shape: 'hold', means: 'Waiting for approval or a final file check.' },
		starting: { label: 'Starting', tone: 'work', shape: 'step1', means: 'Firstline is starting the workflow.' },
		running: { label: 'Checks running', tone: 'work', shape: 'live', means: 'The workflow is checking the change.' },
		merged: { label: 'Merged', tone: 'ok', shape: 'ok', means: 'The repository merged the change.' },
		refused: { label: 'Refused', tone: 'bad', shape: 'stop', means: 'The repository refused the change.' },
		failed: { label: 'Failed', tone: 'bad', shape: 'cross', means: 'The workflow failed.' },
		unknown: { label: 'Unknown', tone: 'warn', shape: 'unknown', means: 'Check the workflow before trying again.' },
		withdrawn: { label: 'Withdrawn', tone: 'idle', shape: 'dash', means: 'This proposal can no longer run.' }
	} satisfies Record<RepositoryChange['state'], Word>,
	callStatus: {
		pending_approval: { label: 'Needs approval', tone: 'call', shape: 'flag', means: 'It runs only if a person approves it.' },
		approved: { label: 'Approved', tone: 'work', shape: 'step1', means: 'Waiting to start. It is checked once more first.' },
		running: { label: 'Running', tone: 'work', shape: 'live', means: 'Running now.' },
		succeeded: { label: 'Succeeded', tone: 'ok', shape: 'ok', means: 'It ran without an error.' },
		failed: { label: 'Failed', tone: 'bad', shape: 'cross', means: 'It ran, and came back with an error.' },
		denied: { label: 'Denied by policy', tone: 'warn', shape: 'stop', means: "A policy rule forbids it, so it didn't run." },
		rejected: { label: 'Rejected', tone: 'warn', shape: 'cross', means: "A person said no, so it didn't run." },
		expired: { label: 'Expired', tone: 'idle', shape: 'dash', means: "Nobody decided in time, so it didn't run." },
		cancelled: { label: 'Cancelled', tone: 'idle', shape: 'dash', means: "It was no longer needed, and didn't run." }
	} satisfies Record<ToolCall['status'], Word>,

	// For a call whose status leaves out whether it ran. A chat uses the same words.
	callEnding: {
		lost: { label: 'May have run', tone: 'warn', shape: 'unknown', means: 'Its answer got lost, so nobody knows how it ended.' },
		unsent: {
			label: "Didn't run",
			tone: 'warn',
			shape: 'stop',
			means: 'It never got to the host or tool server, so nothing changed.'
		},
		dropped: {
			label: 'Approved, but not run',
			tone: 'idle',
			shape: 'dash',
			means: 'Something changed after it was approved, so it was left alone.'
		}
	} satisfies Record<string, Word>,

	toolClass: {
		platform: { label: 'Bookkeeping', tone: 'idle', shape: 'dash', means: 'Changes the incident in Firstline and nothing else.' },
		read: { label: 'Read', tone: 'ok', shape: 'ok', means: 'Looks, and changes nothing.' },
		operate: { label: 'Operate', tone: 'work', shape: 'works', means: 'A reversible nudge, such as a restart.' },
		write: { label: 'Write', tone: 'warn', shape: 'warn', means: 'Changes data or configuration.' },
		dangerous: { label: 'Dangerous', tone: 'bad', shape: 'stop', means: 'Can run anything.' }
	} satisfies Record<ToolCall['class'], Word>,

	effect: {
		allow: { label: 'Allow', tone: 'ok', shape: 'ok', means: 'Runs straight away.' },
		ask: { label: 'Ask', tone: 'warn', shape: 'flag', means: 'A person has to approve it first.' },
		deny: { label: 'Deny', tone: 'bad', shape: 'stop', means: 'Never runs.' }
	} satisfies Record<PolicyRule['effect'], Word>,

	suggestionState: {
		open: {
			label: 'Waits for an admin',
			tone: 'idle',
			shape: 'hold',
			means: 'Until an admin approves it, everything asks as before.'
		},
		approved: { label: 'Approved', tone: 'ok', shape: 'ok', means: 'An admin added it to the rules.' },
		declined: { label: 'Declined', tone: 'idle', shape: 'cross', means: 'An admin said no, so everything asks as before.' },
		expired: { label: 'Ended', tone: 'idle', shape: 'dash', means: 'Nobody answered in time, so everything asks as before.' }
	} satisfies Record<SuggestedRule['state'], Word>,

	mode: {
		observe: { label: 'Observe', tone: 'idle', shape: 'bars1', means: 'Looks and suggests. Every action asks first.' },
		assist: { label: 'Assist', tone: 'work', shape: 'bars2', means: 'Does what policy allows, and asks about the rest.' },
		autonomous: { label: 'Autonomous', tone: 'warn', shape: 'bars3', means: 'Also does what policy allows only in this mode.' }
	} satisfies Record<Run['mode'], Word>,

	questionStatus: {
		open: { label: 'Needs an answer', tone: 'call', shape: 'flag', means: 'The responder is waiting for an answer.' },
		answered: { label: 'Answered', tone: 'ok', shape: 'ok', means: 'Someone answered.' },
		withdrawn: { label: 'Withdrawn', tone: 'idle', shape: 'dash', means: 'No longer needed.' }
	} satisfies Record<Question['status'], Word>,

	pageStatus: {
		held: { label: 'Held', tone: 'idle', shape: 'hold', means: 'Nobody is in hours, so it waits until someone is.' },
		active: { label: 'Paging', tone: 'call', shape: 'live', means: 'Someone is being paged now.' },
		acked: { label: 'Acknowledged', tone: 'ok', shape: 'ok', means: 'A person saw it.' },
		exhausted: {
			label: 'Nobody answered',
			tone: 'bad',
			shape: 'stop',
			means: 'The escalation ended without an answer. It pages again later.'
		},
		cancelled: { label: 'Cancelled', tone: 'idle', shape: 'dash', means: 'No longer needed.' }
	} satisfies Record<Page['status'], Word>,

	urgency: {
		normal: { label: 'Normal', tone: 'idle', shape: 'bars1', means: 'Waits for working hours.' },
		urgent: { label: 'Urgent', tone: 'bad', shape: 'bars3', means: 'Ignores working hours.' }
	} satisfies Record<Page['urgency'], Word>,

	pageReason: {
		question: { label: 'A question', tone: 'call', shape: 'flag', means: 'The responder asked something.' },
		approval: {
			label: 'An approval',
			tone: 'call',
			shape: 'flag',
			means: 'The responder wants to do something that needs a yes.'
		},
		requested: { label: 'Asked for', tone: 'call', shape: 'flag', means: 'The responder or a person asked for someone.' },
		severity: { label: 'Severity', tone: 'bad', shape: 'bars3', means: 'The incident is severe enough to page for.' },
		responder_unavailable: {
			label: 'No responder',
			tone: 'warn',
			shape: 'warn',
			means: "The responder can't work, so a person has to."
		},
		handover: { label: 'Handed over', tone: 'warn', shape: 'flag', means: 'The responder stopped and passed it on.' },
		unresolved: { label: 'Still open', tone: 'warn', shape: 'hold', means: 'It has been open too long.' }
	} satisfies Record<PageReason['kind'], Word>,

	deliveryStatus: {
		pending: { label: 'Pending', tone: 'idle', shape: 'step0', means: 'Waiting to be sent.' },
		sending: { label: 'Sending', tone: 'work', shape: 'live', means: 'Being sent now.' },
		sent: { label: 'Sent', tone: 'work', shape: 'step3', means: 'Sent. Not acknowledged yet.' },
		failed: { label: 'Failed', tone: 'bad', shape: 'cross', means: "It couldn't be sent." },
		acked: { label: 'Acknowledged', tone: 'ok', shape: 'ok', means: 'Acknowledged through this channel.' },
		dropped: {
			label: 'Stopped',
			tone: 'idle',
			shape: 'dash',
			means: 'No longer needed, so it is not sent again. It may not have got through.'
		}
	} satisfies Record<PageDelivery['status'], Word>,

	maintenanceStatus: {
		scheduled: { label: 'Scheduled', tone: 'idle', shape: 'step0', means: 'It starts by itself at the start time.' },
		active: { label: 'Under way', tone: 'work', shape: 'works', means: "Its components don't open incidents." },
		completed: { label: 'Completed', tone: 'ok', shape: 'ok', means: 'Finished.' },
		cancelled: { label: 'Cancelled', tone: 'idle', shape: 'cross', means: "It didn't happen." }
	} satisfies Record<Maintenance['status'], Word>,

	checkState: {
		ok: { label: 'OK', tone: 'ok', shape: 'ok', means: 'The last signal said it was fine.' },
		firing: { label: 'Firing', tone: 'bad', shape: 'stop', means: 'The source says something is wrong.' },
		unknown: { label: 'Unknown', tone: 'idle', shape: 'unknown', means: 'Nothing heard yet, or its state was cleared.' }
	} satisfies Record<Check['state'], Word>,

	jobState: {
		running: { label: 'Running', tone: 'work', shape: 'live', means: 'It has started and not finished yet.' },
		ok: { label: 'Finished', tone: 'ok', shape: 'ok', means: 'The job said that it worked.' },
		failed: { label: 'Failed', tone: 'bad', shape: 'stop', means: 'The job said that it failed.' },
		unfinished: { label: "Didn't finish", tone: 'bad', shape: 'cross', means: 'It started, and nothing came in time.' },
		unknown: { label: 'Unknown', tone: 'idle', shape: 'unknown', means: 'It may have ended while nobody could hear it.' },
		logged: { label: 'Note', tone: 'idle', shape: 'dash', means: 'The job only left a note.' }
	} satisfies Record<MonitorRun['state'], Word>,

	// The API says this with three fields.
	runnerState: {
		online: { label: 'Connected', tone: 'ok', shape: 'ok', means: 'The responder can work on this host.' },
		offline: {
			label: 'Offline',
			tone: 'warn',
			shape: 'warn',
			means: "Its runner isn't connected, so nothing can be done there."
		},
		revoked: { label: 'Cut off', tone: 'idle', shape: 'cross', means: "Its runner was cut off and can't come back." }
	}
};

export type WordGroup = keyof typeof words;

/** The word for one value: `word('severity', incident.severity).label`. */
export function word<G extends WordGroup>(group: G, value: keyof (typeof words)[G]): Word {
	return words[group][value] as Word;
}

/** Options for a `Select` from a group of words, in the order above. */
export function options<G extends WordGroup>(
	group: G
): { value: keyof (typeof words)[G] & string; label: string; help: string }[] {
	return (Object.entries(words[group]) as [keyof (typeof words)[G] & string, Word][]).map(([value, w]) => ({
		value,
		label: w.label,
		help: w.means
	}));
}

/** Plain names for the enums that aren't statuses. */
export const labels = {
	role: { viewer: 'Viewer', responder: 'Responder', admin: 'Admin' } satisfies Record<User['role'], string>,
	actor: {
		system: 'Firstline',
		agent: 'Responder',
		user: 'A person',
		token: 'An API token',
		provider: 'A paging provider'
	} satisfies Record<Actor['kind'], string>,
	tokenScope: {
		read: 'Read everything',
		changes: 'Record changes',
		agent: 'Work incidents over MCP',
		admin: 'Administer'
	} satisfies Record<ApiToken['scope'], string>,
	timeline: {
		opened: 'Opened',
		reopened: 'Reopened',
		status: 'Status',
		severity: 'Severity',
		owner: 'Owner',
		component: 'Component',
		alert: 'Alert',
		recovery: 'Recovery',
		update: 'Public update',
		note: 'Note',
		message: 'Message',
		tool: 'Action',
		approval: 'Approval',
		question: 'Question',
		answer: 'Answer',
		page: 'Page',
		responder: 'Responder',
		resolved: 'Resolved',
		postmortem: 'Postmortem',
		settings: 'Setting'
	} satisfies Record<TimelineEntry['kind'], string>
};

export const toolLabels: Record<string, string> = {
	propose_change: 'Propose a repository change',
	suggest_rule: 'Suggest a rule',
	repo_log: 'View commit history',
	repo_show: 'Show changes',
	repo_read: 'Read a file',
	repo_search: 'Search files'
};

/**
 * What a tool does, for somebody who doesn't know its name: what they're asked to approve, and
 * what the responder is doing meanwhile. `{}` is what the call acts on, `{network}` is
 * another of its arguments, and the host comes after it. Pages, chats
 * and the console's approvals all say it like this. `mise run api` copies it for the server.
 */
export const toolActions: Record<string, [ask: string, doing: string]> = {
	docker_list: ['List the containers', 'Listing the containers'],
	docker_inspect: ['Look at the container {}', 'Looking at the container {}'],
	docker_logs: ['Read the log of {}', 'Reading the log of {}'],
	docker_stats: ['Measure what {} uses', 'Measuring what {} uses'],
	docker_restart: ['Restart {}', 'Restarting {}'],
	docker_start: ['Start {}', 'Starting {}'],
	docker_network_connect: ['Connect {} to the network {network}', 'Connecting {} to the network {network}'],
	docker_stop: ['Stop {}', 'Stopping {}'],
	compose_up: ['Start or update the project in {}', 'Starting or updating the project in {}'],
	systemd_status: ['Look at the service {}', 'Looking at the service {}'],
	systemd_failed: ['List the failed services', 'Listing the failed services'],
	systemd_restart: ['Restart the service {}', 'Restarting the service {}'],
	journal: ['Read the system log of {}', 'Reading the system log of {}'],
	read_web_page: ['Read a page on {}', 'Reading a page on {}'],
	search_web: ['Search the web for {}', 'Searching the web for {}'],
	http_check: ['Try the address {}', 'Trying the address {}'],
	tcp_check: ['Try to connect to {}', 'Trying to connect to {}'],
	host_info: ['Look at the load and memory', 'Looking at the load and memory'],
	disk_usage: ['Look at the disk space', 'Looking at the disk space'],
	processes: ['Look at the busiest processes', 'Looking at the busiest processes'],
	read_file: ['Read the file {}', 'Reading the file {}'],
	list_dir: ['List the files in {}', 'Listing the files in {}'],
	zfs_status: ['Look at the storage pools', 'Looking at the storage pools'],
	smart_status: ['Look at the health of the disk {}', 'Looking at the health of the disk {}'],
	shell: ['Run a command', 'Running a command'],
	run_command: ['Run a script', 'Running a script'],
	kube_get: ['List the {} in the cluster', 'Listing the {} in the cluster'],
	kube_describe: ['Look at {} in the cluster', 'Looking at {} in the cluster'],
	kube_logs: ['Read the log of the pod {}', 'Reading the log of the pod {}'],
	kube_rollout_restart: ['Restart {}', 'Restarting {}'],
	kube_delete_pod: ['Delete the pod {}', 'Deleting the pod {}'],
	find_key: ['Look for a key in the store {}', 'Looking for a key in the store {}'],
	suggest_rule: ['Suggest a rule', 'Suggesting a rule'],
	propose_change: ['Change files in {}', 'Proposing a change to files in {}'],
	repo_log: ['Look at the latest commits in {}', 'Looking at the latest commits in {}'],
	repo_show: ['Look at a change in {}', 'Looking at a change in {}'],
	repo_read: ['Read a file in {}', 'Reading a file in {}'],
	repo_search: ['Search the files in {}', 'Searching the files in {}'],
	get_incident: ['Read the incident', 'Reading the incident'],
	get_checks: ['Look at the checks', 'Looking at the checks'],
	list_components: ['List the components', 'Listing the components'],
	get_component: ['Look at a component', 'Looking at a component'],
	list_runners: ['List the hosts', 'Listing the hosts'],
	recent_changes: ['Look at what changed lately', 'Looking at what changed lately'],
	record_change: ['Note a change that was made', 'Noting a change that was made'],
	search_incidents: ['Search earlier incidents', 'Searching earlier incidents'],
	list_runbooks: ['List the runbooks', 'Listing the runbooks'],
	get_runbook: ['Read a runbook', 'Reading a runbook'],
	recall: ['Look for earlier notes', 'Looking for earlier notes'],
	remember: ['Note something for next time', 'Noting something for next time'],
	update_memory: ['Correct an earlier note', 'Correcting an earlier note'],
	update_my_runbook: ['Update its own runbook', 'Updating its own runbook'],
	add_note: ['Add a note', 'Adding a note'],
	mark_practice: ['Record that this is a practice run', 'Recording that this is a practice run'],
	set_status: ['Change the incident’s status', 'Changing the incident’s status'],
	set_severity: ['Change the severity', 'Changing the severity'],
	set_component_status: ['Change a component’s status', 'Changing a component’s status'],
	set_public_title: ['Change the public title', 'Changing the public title'],
	set_summary: ['Write the summary', 'Writing the summary'],
	post_update: ['Post a public update', 'Posting a public update'],
	write_postmortem: ['Write the postmortem', 'Writing the postmortem'],
	merge_incidents: ['Merge incidents', 'Merging incidents'],
	clear_check: ['Clear a check that its source forgot', 'Clearing a check that its source forgot'],
	resolve_incident: ['Resolve the incident', 'Resolving the incident'],
	hold_resolve: ['Set if the incident may end by itself', 'Setting if the incident may end by itself'],
	schedule_followup: ['Plan another look', 'Planning another look'],
	ask_human: ['Ask a person', 'Asking a person'],
	withdraw_question: ['Take back a question', 'Taking back a question'],
	page_human: ['Page somebody', 'Paging somebody'],
	propose_fix: ['Suggest a fix', 'Suggesting a fix']
};
