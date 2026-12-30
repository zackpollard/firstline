import BookOpen from '@lucide/svelte/icons/book-open';
import FileCode from '@lucide/svelte/icons/file-code';
import KeyRound from '@lucide/svelte/icons/key-round';
import Pencil from '@lucide/svelte/icons/pencil';
import Play from '@lucide/svelte/icons/play';
import Power from '@lucide/svelte/icons/power';
import Trash2 from '@lucide/svelte/icons/trash-2';
import { api, call, type Monitor } from '#lib/api/index.ts';
import { milliseconds } from '#lib/config/history.ts';
import { switched } from '#lib/config/monitors.ts';
import { names } from '#lib/data/index.ts';
import { visible } from '#lib/format.ts';
import { session } from '#lib/session.svelte.ts';
import { confirm, toast, type MenuItem } from '#lib/ui/index.ts';

const at = (id: string) => ({ params: { path: { id } } });

/** What people can do with a monitor, from the list and from its own page. `MonitorSheets` shows what's open. */
export class MonitorActions {
	editing = $state.raw<Monitor>();
	/** The open instructions. The address is only there right after it was made. */
	setup = $state.raw<{ id: string; url?: string; before?: string | null }>();
	/** What's shown as a config file: these monitors, or all. */
	text = $state.raw<{ title: string; ids?: string[] }>();

	constructor(
		readonly reload: () => Promise<unknown>,
		readonly gone: () => unknown = () => {}
	) {}

	runNow = async (monitor: Monitor) => {
		const ran = await call(api.POST('/api/v1/monitors/{id}/run', at(monitor.id)));
		await this.reload();
		const runner = ran.runnerId && names.runner(ran.runnerId);
		// Somebody may have put it right since, and only the runner can tell.
		if (runner && ran.uncheckedSince && ran.lastError)
			toast.error(`${runner} will be asked to check ${monitor.name} again. Last time: ${visible(ran.lastError)}`);
		else if (runner) toast.ok(`${runner} will check ${monitor.name} in a moment.`);
		else if (ran.uncheckedSince) toast.error(`Firstline couldn't check ${monitor.name}: ${visible(ran.lastError)}`);
		else if (ran.lastError) toast.error(`${monitor.name} failed: ${visible(ran.lastError)}`);
		else if (monitor.kind === 'app')
			// An app report's problems say what's wrong, so its own answer only says the app answered.
			toast.ok(`${monitor.name} answered${ran.lastLatencyMs === null ? '' : ` in ${milliseconds(ran.lastLatencyMs)}`}.`);
		else
			toast.ok(
				`${monitor.name} is fine${ran.lastLatencyMs === null ? '' : `, and answered in ${milliseconds(ran.lastLatencyMs)}`}.`
			);
	};

	replaceAddress = async (monitor: Monitor) => {
		let url = '';
		const replace = async () => ({ url } = await call(api.POST('/api/v1/monitors/{id}/rotate', at(monitor.id))));
		// One that only has a slug loses nothing.
		if (!monitor.tokenHint) await replace();
		else if (
			!(await confirm({
				title: `Replace the address of ${monitor.name}?`,
				body: 'The old one stops working at once. The job has to call the new one before its next report is due.',
				action: 'Replace address',
				danger: true,
				run: replace
			}))
		)
			return;
		this.setup = { id: monitor.id, url, before: monitor.lastRunAt };
		await this.reload();
	};

	turn = async (monitor: Monitor) => {
		const enabled = !monitor.enabled;
		await call(api.PUT('/api/v1/monitors/{id}', { ...at(monitor.id), body: switched(monitor, enabled) }));
		await this.reload();
		toast.ok(enabled ? `${monitor.name} is on.` : `${monitor.name} is off. Its check is unknown until you turn it on again.`);
	};

	remove = async (monitor: Monitor) => {
		const gone = await confirm({
			title: `Delete ${monitor.name}?`,
			body: `Its check and history are deleted too. This can't be undone.${monitor.kind === 'heartbeat' ? ' Its address stops working, so take it out of the job as well.' : ''}`,
			action: 'Delete monitor',
			danger: true,
			run: () => call(api.DELETE('/api/v1/monitors/{id}', at(monitor.id)))
		});
		if (!gone) return;
		toast.ok(`${monitor.name} deleted.`);
		await this.reload();
		await this.gone();
	};

	/** The first of these is what people do most. A monitor's page has that and Edit as buttons, and `rest` in the menu. */
	menu = (monitor: Monitor, rest = false): (MenuItem | 'line')[] => {
		const managed = monitor.managed && 'It comes from your config files';
		const heartbeat = monitor.kind === 'heartbeat';
		return [
			...(rest
				? []
				: [
						heartbeat
							? { label: 'How it reports in', icon: BookOpen, run: () => (this.setup = { id: monitor.id }) }
							: {
									label: 'Check now',
									icon: Play,
									needs: 'responder' as const,
									blocked: !monitor.enabled && "It's off",
									run: () => this.runNow(monitor)
								},
						{ label: 'Edit', icon: Pencil, needs: 'admin' as const, blocked: managed, run: () => (this.editing = monitor) }
					]),
			...(heartbeat
				? [
						{
							label: monitor.tokenHint ? 'Replace the address' : 'Give it an address',
							icon: KeyRound,
							needs: 'admin' as const,
							blocked: managed,
							run: () => this.replaceAddress(monitor)
						}
					]
				: []),
			{
				label: 'Show as config file',
				icon: FileCode,
				run: () => (this.text = { title: `${monitor.name} as a config file`, ids: [monitor.id] })
			},
			{
				label: monitor.enabled ? 'Turn off' : 'Turn on',
				icon: Power,
				needs: 'admin',
				blocked: managed,
				run: () => this.turn(monitor)
			},
			...(session.can('admin')
				? (['line', { label: 'Delete', icon: Trash2, danger: true, blocked: managed, run: () => this.remove(monitor) }] as const)
				: [])
		];
	};
}
