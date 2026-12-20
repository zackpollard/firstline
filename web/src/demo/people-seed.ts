import { DAY, instantOf, startOfWeek, wallOf } from '../lib/people/zoned.ts';
import type { Db } from './db.ts';

const MIN = 60_000;
const HOUR = 60 * MIN;

/** More of what the on-call, responder and settings pages can show: things from files, things that failed, things that ended. */
export function withPeople(db: Db, now: number): Db {
	const at = (msAgo: number) => new Date(now - msAgo).toISOString();
	const old = { createdAt: at(200 * DAY), updatedAt: at(30 * DAY) };
	const priya = { kind: 'user' as const, id: 'usr_priya' };

	const ines = {
		...db.users.find((u) => u.id === 'usr_mette')!,
		...{ id: 'usr_ines', name: 'Ines Duarte', email: 'ines@harbourlane.example', role: 'responder' as const },
		...{ hasPassword: false, ssoLinked: true, managed: true, timezone: 'Europe/Lisbon', lastLoginAt: null },
		// The file says what she's called, and leaves her time zone and hours to her.
		managedFields: { name: true, timezone: false, hours: false },
		hours: [{ days: [5, 6], start: '20:00', end: '02:00' }]
	};
	const vega = db.runners.find((r) => r.name === 'vega')!;
	const ceres = {
		...vega,
		...{
			id: 'run_ceres',
			name: 'ceres',
			labels: {},
			version: '0.2.9',
			tools: [],
			revokedAt: at(80 * DAY),
			lastSeenAt: at(80 * DAY)
		}
	};
	const token = { labels: {}, createdBy: 'usr_priya', runnerId: null, usedAt: null };

	const history = (
		[
			['settings.paging', 'settings', 'paging', 3 * DAY, {}],
			['channel.put', 'channel', 'chn_priya_call', 4 * DAY, {}],
			['secret.put', 'secret', 's3_status', 6 * DAY, {}],
			['rota.put', 'rota', 'rot_primary', 30 * DAY, {}],
			['escalation.put', 'escalation', 'esc_default', 30 * DAY, {}],
			['mcp.put', 'mcp_server', 'mcp_storage', 50 * DAY, {}],
			['runner.revoke', 'runner', 'run_ceres', 80 * DAY, {}],
			['token.create', 'token', 'tok_ci', 120 * DAY, { scope: 'changes' }]
		] as const
	).map(([action, objectKind, objectId, ago, data]) => ({
		action,
		objectKind,
		objectId,
		objectName: '',
		data,
		actor: priya,
		createdAt: at(ago)
	}));
	// Enough of them that the log needs a second page.
	const nightly = Array.from({ length: 70 }, (_, i) => ({
		...{
			action: 'component.save',
			objectKind: 'component',
			objectId: i % 3 ? 'cmp_photos' : 'cmp_mail',
			objectName: '',
			data: {}
		},
		...{ actor: { kind: 'token' as const, id: 'tok_ci' }, createdAt: at((130 + i) * DAY) }
	}));
	const audit = [...db.audit, ...history, ...nightly]
		.toSorted((a, b) => b.createdAt.localeCompare(a.createdAt))
		.map((entry, i, all) => ({ ...entry, seq: all.length - i, id: `aud_${all.length - i}` }));

	// Turns change on Mondays at nine, as they would if a person had set them up.
	const monday = instantOf(startOfWeek(wallOf(now, 'Europe/London')) + 9 * HOUR, 'Europe/London');
	const rotas = db.rotas.map((rota, i) => ({ ...rota, startsAt: new Date(monday - (i ? 42 : 49) * DAY).toISOString() }));

	// Priya is away for the middle of her next turn.
	const away = (days: number, hour: number) => new Date(monday + days * DAY + (hour - 9) * HOUR).toISOString();
	const rotaOverrides = db.rotaOverrides.map((o) => ({ ...o, userId: 'usr_tom', startsAt: away(9, 18), endsAt: away(12, 9) }));

	return {
		...db,
		rotas,
		rotaOverrides,
		users: [...db.users, ines],
		sessions: [
			...db.sessions,
			{
				...{ id: 'ses_3', userId: 'usr_tom', createdAt: at(4 * DAY), lastSeenAt: at(50 * MIN), expiresAt: at(-26 * DAY) },
				current: true,
				userAgent: 'Mozilla/5.0 (Linux; Android 16; Pixel 9) AppleWebKit/537.36 Chrome/143.0.0.0 Mobile Safari/537.36'
			}
		],
		escalation: [
			...db.escalation,
			{
				...{ id: 'esc_alarms', slug: 'alarms', name: 'House alarms', isDefault: false, repeat: 3, managed: true, ...old },
				steps: [
					{
						targets: [
							{ kind: 'user', id: 'usr_priya' },
							{ kind: 'user', id: 'usr_ines' }
						],
						waitMinutes: 3
					}
				]
			}
		],
		channels: [
			...db.channels,
			{
				...db.channels.find((c) => c.id === 'chn_priya_call')!,
				...{
					id: 'chn_ines_call',
					userId: 'usr_ines',
					name: 'Call me',
					summary: '+351 555 0142',
					position: 0,
					testedAt: at(30 * DAY)
				}
			}
		],
		runners: [...db.runners, ceres],
		runnerTokens: [
			...db.runnerTokens,
			{
				...token,
				id: 'rtk_old',
				name: 'juno',
				runnerId: 'run_juno',
				createdAt: at(200 * DAY),
				expiresAt: at(199 * DAY),
				usedAt: at(200 * DAY)
			},
			{ ...token, id: 'rtk_lapsed', name: 'lyra', createdAt: at(2 * DAY), expiresAt: at(2 * DAY - 60 * MIN) }
		],
		settings: {
			...db.settings,
			// The files decide how long things are kept.
			managed: { retention: true },
			publish: {
				targets: [
					...db.settings.publish.targets,
					{
						id: 'pages',
						kind: 'github',
						repository: 'harbour-lane/status',
						branch: 'gh-pages',
						secretName: 'github_pages',
						enabled: true
					}
				]
			}
		},
		secrets: [...db.secrets, 'smtp_password'],
		publishStatus: [
			...db.publishStatus,
			{
				targetId: 'pages',
				lastSuccess: null,
				lastAttempt: at(9 * MIN),
				lastError: "there's no stored secret called github_pages"
			}
		],
		audit
	};
}
