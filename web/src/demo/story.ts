import type { Story } from './operations.ts';
import type { World } from './world.ts';

const AGENT = (runId: string) => ({ kind: 'agent', id: runId }) as const;

/** What the responder and the checks do by themselves, so the live parts of the console have something to show. */
export function tellStory(world: World, lively: boolean): Story & { stop(): void } {
	const timers = new Set<ReturnType<typeof setTimeout>>();
	const after = (seconds: number, then: () => void) => {
		const timer = setTimeout(() => {
			timers.delete(timer);
			try {
				then();
			} catch (error) {
				console.error('The demo story went wrong:', error);
			}
		}, seconds * 1000);
		timer.unref?.();
		timers.add(timer);
	};

	const open = (incidentId: string) => world.db.incidents.find((i) => i.id === incidentId && i.status !== 'resolved');
	const runOf = (incidentId: string) => world.db.runs.find((r) => r.incidentId === incidentId && !r.endedAt);

	/** The responder says something, if it's still on the incident. */
	const says = (incidentId: string, text: string) => {
		if (runOf(incidentId)) world.say(incidentId, 'out', 'text', text);
	};
	const runs = (
		incidentId: string,
		name: string,
		runnerId: string | null,
		args: object,
		output: string,
		seconds: number,
		then?: () => void
	) => {
		const run = runOf(incidentId);
		if (!run) return;
		const call = world.addCall(
			incidentId,
			AGENT(run.id),
			name,
			runnerId,
			args,
			name === 'docker_restart' ? { decisionWhy: 'Restarts are allowed, up to 3 times for each container.' } : {}
		);
		after(seconds, () => {
			world.setCall(call.id, { status: 'succeeded', output, finishedAt: world.now() });
			then?.();
		});
	};

	// While the approval waits, the responder keeps an eye on things.
	function watch(round: number) {
		after(14, () => {
			if (!open('inc_142') || round > 10) return;
			if (world.db.toolCalls.some((c) => c.tool === 'storage__set_quota' && c.status === 'pending_approval')) {
				runs(
					'inc_142',
					'http_check',
					'run_atlas',
					{ url: 'http://photos-web:3001/ping' },
					'GET http://photos-web:3001/ping\n502 Bad Gateway in 11 ms\n',
					2
				);
			}
			watch(round + 1);
		});
	}

	// Something small goes wrong and gets better without anyone.
	function blip() {
		after(50, () => {
			const check = world.setCheck('chk_recipes-website', 'firing', 'Timeout after 10 s');
			world.patch(world.db.checks, check.id, { impact: 'degraded' });
			world.recompute();
			const incident = world.openIncident(world.system, {
				title: 'Recipes is degraded',
				severity: 'minor',
				parts: [['cmp_recipes', 'degraded']],
				checks: [check],
				automatic: true
			});
			world.postUpdate(world.system, incident, "We're investigating a problem with Recipes.");
			story.opened(incident.id);
			after(35, () => {
				world.setCheck(check.id, 'ok', '200 OK');
				if (open(incident.id)) world.setStatus(world.system, world.incident(incident.id), 'monitoring');
			});
			after(60, () => {
				if (open(incident.id))
					world.setStatus(world.system, world.incident(incident.id), 'resolved', 'Every check has been fine for a while.');
			});
		});
	}

	const story: Story & { stop(): void } = {
		approved(callId) {
			const proposal = world.db.proposals.find((p) => p.id === callId);
			if (proposal) {
				after(1, () => {
					proposal.state = 'starting';
					proposal.sentence = 'Starting the repository workflow.';
					world.setCall(callId, { status: 'running', startedAt: world.now() });
				});
				after(3, () => {
					proposal.state = 'running';
					proposal.sentence = 'The repository is testing the change.';
					proposal.runUrl = 'https://github.com/harbourlane/deploy/actions/runs/184';
					proposal.pullUrl = 'https://github.com/harbourlane/deploy/pull/72';
					world.setCall(callId, { status: 'running' });
				});
				after(23, () => {
					proposal.state = 'merged';
					proposal.sentence = 'The change was merged. Hosts will pick it up automatically.';
					world.setCall(callId, { status: 'succeeded', output: proposal.sentence, finishedAt: world.now() });
				});
				return;
			}
			const call = world.find(world.db.toolCalls, callId);
			const incidentId = call.incidentId;
			after(0.8, () =>
				world.setCall(callId, {
					status: 'running',
					startedAt: world.now(),
					deadlineAt: new Date(Date.now() + 30_000).toISOString()
				})
			);
			if (call.tool === 'run_command') {
				after(3.5, () => {
					world.setCall(callId, {
						status: 'succeeded',
						output:
							'successfully removed 1 locks\nID        Time                 Host   Paths\n4c81d02e  2026-12-21 04:12:09  atlas  /srv\n1 snapshots\n',
						finishedAt: world.now()
					});
					if (!incidentId) return;
					world.say(incidentId, 'in', 'approval', `${call.tool} was approved and succeeded.`);
					after(2, () => says(incidentId, 'The lock is gone, so the next backup can start once the health check is fixed.'));
				});
				return;
			}
			after(3.5, () => {
				world.setCall(callId, {
					status: 'succeeded',
					output: 'tank/apps/photos-db  quota 40G -> 60G\n',
					finishedAt: world.now()
				});
				if (!incidentId) return;
				world.say(incidentId, 'in', 'approval', `${call.tool} was approved and succeeded.`);
				after(2, () => says(incidentId, 'The quota is 60 GB now. Restarting the database so it can recover.'));
				after(3.5, () =>
					runs(incidentId, 'docker_restart', 'run_atlas', { container: 'photos-db' }, 'photos-db restarted\n', 4, () => {
						says(incidentId, 'It finished recovering and takes connections. I’ll watch it for a few minutes.');
						for (const check of world.db.checks.filter((c) => c.incidentId === incidentId && c.state === 'firing'))
							world.setCheck(check.id, 'ok', 'OK');
						const incident = open(incidentId);
						if (!incident) return;
						const run = runOf(incidentId);
						const by = run ? AGENT(run.id) : world.system;
						world.setStatus(by, incident, 'monitoring');
						world.postUpdate(by, world.incident(incidentId), "Photos is back. We're watching it to make sure it stays that way.");
					})
				);
			});
		},
		rejected(callId, comment) {
			const { incidentId, tool } = world.find(world.db.toolCalls, callId);
			if (!incidentId) return;
			const then =
				tool === 'run_command'
					? 'I won’t ask for that key again. Somebody has to remove the lock by hand before the next backup.'
					: 'I’ll leave the quota alone and look for another way.';
			after(3, () => says(incidentId, comment ? `Understood: “${comment}” ${then}` : `Understood. ${then}`));
		},
		answered(questionId) {
			const { incidentId, answer } = world.find(world.db.questions, questionId);
			after(3, () => says(incidentId, `Thanks. I’ve put “${answer}” in the notes for the follow-up.`));
		},
		spokenTo(incidentId) {
			if (!runOf(incidentId)) return;
			world.setRun(incidentId, { status: 'working' });
			after(4, () => says(incidentId, 'On it. I’ll take that into account and tell you what I find.'));
		},
		opened(incidentId) {
			const id = world.id('rsp');
			const now = world.now();
			world.db.runs.unshift({
				id,
				incidentId,
				engine: 'claude-code',
				model: 'sonnet',
				mode: 'assist',
				status: 'working',
				attempt: 0,
				failures: 0,
				turns: 0,
				actions: 0,
				activeMs: 0,
				inputTokens: 0,
				outputTokens: 0,
				costUsd: 0,
				error: '',
				nextAt: null,
				createdAt: now,
				startedAt: now,
				endedAt: null,
				updatedAt: now
			});
			world.touch(world.incident(incidentId), { ownerKind: 'agent' });
			world.note(incidentId, 'responder', world.system, 'The responder started', 'Claude Code in assist mode.', { runId: id });
			world.publish('run.changed', incidentId, id);
			after(4, () => {
				const incident = open(incidentId);
				if (!incident) return;
				if (incident.status === 'triggered') world.setStatus(AGENT(id), incident, 'investigating');
				says(incidentId, 'Looking into it. First, what is running.');
				runs(
					incidentId,
					'docker_ps',
					'run_juno',
					{},
					'NAME       STATUS\nrecipes    Up 26 hours (healthy)\nmail       Up 11 days (healthy)\n',
					2,
					() =>
						says(incidentId, 'Everything is up, so it may only be slow. I’ll wait for the next check before I touch anything.')
				);
			});
		},
		stop() {
			for (const timer of timers) clearTimeout(timer);
			timers.clear();
		}
	};

	if (lively) {
		watch(1);
		blip();
	}
	return story;
}
