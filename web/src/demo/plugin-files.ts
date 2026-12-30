/** The files of the demo's plugins, as somebody would share them. */

/** Its runbook, which is a draft in the demo. */
export const heatingBook =
	"1. Ask for the pressure with `heating-status`. Under 1 bar the boiler stops by itself.\n2. Somebody at home has to fill it up. Say so, and don't restart anything.\n3. If the pressure is fine, look at the log of the bridge that talks to the boiler.\n";

const heating = {
	format: 1,
	id: 'heating',
	needs: '0.24',
	name: 'Heating',
	version: '1.0.0',
	by: 'Marlow Controls',
	home: 'https://heating.example/firstline',
	content: {
		fields: [
			{ name: 'url', label: 'Address', type: 'url', required: true, help: 'The one you open in a browser.' },
			{ name: 'token', label: 'API token', type: 'secret', required: true, help: 'One that can only read is enough.' }
		],
		requests: [
			{
				name: 'heating-status',
				description: 'Says whether the boiler runs, and its pressure.',
				class: 'read',
				method: 'GET',
				url: '${url}/api/status',
				headers: { Authorization: 'Bearer {{secret.token}}' },
				answer: {
					fields: [
						{ name: 'State', path: 'boiler.state' },
						{ name: 'Pressure', path: 'boiler.pressure' }
					]
				}
			}
		],
		monitors: [
			{
				name: 'Heating faults',
				kind: 'app',
				request: 'heating-status',
				intervalSeconds: 1800,
				read: { list: 'boiler.faults', only: { active: ['true'] }, id: ['code'], text: ['message'] },
				help: 'Check the pressure before you reset the boiler.'
			}
		],
		runbooks: [
			{
				slug: 'heating-cold',
				title: 'The heating stays cold',
				checks: ['Heating*'],
				body: heatingBook
			}
		]
	}
};

const newer = {
	...heating,
	version: '1.1.0',
	content: {
		...heating.content,
		monitors: [{ ...heating.content.monitors[0]!, intervalSeconds: 600 }],
		requests: [
			{
				...heating.content.requests[0]!,
				description: 'Says whether the boiler runs, its pressure and its last fault.',
				answer: { fields: [...heating.content.requests[0]!.answer.fields, { name: 'Last fault', path: 'boiler.fault' }] }
			},
			{
				name: 'heating-reset',
				description: 'Resets the boiler after a fault. It starts again within a minute.',
				class: 'operate',
				method: 'POST',
				url: '${url}/api/boiler/reset',
				headers: { Authorization: 'Bearer {{secret.token}}' }
			}
		],
		runbooks: [
			{
				...heating.content.runbooks[0]!,
				body: `${heating.content.runbooks[0]!.body}4. A fault that comes back after one reset needs a technician.\n`
			}
		]
	}
};

const library = {
	format: 1,
	id: 'library',
	needs: '0.24',
	name: 'Photo library',
	version: '2.0.0',
	by: 'Harbour Lane Tools',
	home: 'https://tools.example/library',
	content: {
		fields: [
			{
				name: 'url',
				label: 'Address',
				type: 'url',
				required: true,
				help: 'The one you open in a browser, or the one inside your network.'
			},
			{ name: 'key', label: 'API key', type: 'secret', required: true, help: 'It needs queue.read and storage.read.' }
		],
		requests: [
			{
				name: 'library-queues',
				description: 'Lists the queues with how many jobs wait and failed. Look here when new photos have no thumbnails.',
				class: 'read',
				method: 'GET',
				url: '${url}/api/queues',
				headers: { 'x-api-key': '{{secret.key}}' },
				answer: { fields: [{ name: 'Queues', path: '*' }] }
			},
			{
				name: 'library-resume',
				description: 'Lets a paused queue go on.',
				class: 'operate',
				method: 'PUT',
				url: '${url}/api/queues/{queue}',
				headers: { 'x-api-key': '{{secret.key}}' },
				body: { paused: false }
			}
		],
		runbooks: [
			{
				slug: 'library-disk-full',
				title: 'The disk with the photos is full',
				checks: ['Photos*'],
				body: '1. Find out what grew: backups of the database, videos made for the browser, or the photos themselves.\n2. **Never delete anything in `upload/`.** Those are the originals.\n3. Thumbnails can be made again, but that takes hours. Leave that decision to a person.\n4. Uploads work again on their own once there is room.\n'
			}
		],
		monitors: [
			{
				name: 'Paused photo queues',
				kind: 'app',
				request: 'library-queues',
				intervalSeconds: 1800,
				read: { only: { isPaused: ['true'] }, text: ['name'] },
				help: 'Look for a failed job before you resume the queue.'
			}
		],
		checkRules: [{ name: 'faces', matchName: '*search*', impact: 'degraded', graceSeconds: 300 }],
		toolServers: [{ slug: 'library', name: 'Photo library', url: '${url}/mcp', class: 'write', readTools: ['list_*'] }]
	}
};

/** One with code, which adds a secret store. The demo runs none of it. */
const lockers = {
	format: 1,
	id: 'lockers',
	name: 'House lockers',
	version: '1.2.0',
	by: 'Marlow Controls',
	home: 'https://lockers.example/firstline',
	provides: [
		{
			family: 'secretStore',
			kind: 'lockers',
			name: 'House lockers',
			description: 'Secrets in lockers with a number.',
			fields: [
				{ name: 'address', label: 'Address', type: 'url', required: true },
				{ name: 'token', label: 'Token', type: 'secret', required: true, help: 'Under Settings > Access. Reading is enough.' }
			]
		}
	],
	code: 'exports.lockers = { … }'
};

const text = (file: object) => `${JSON.stringify(file, null, '  ')}\n`;
export const installedFile = text(heating);
export const installedCode = text(lockers);
/** What's at any address in the demo. */
export const fileAt = (address: string) =>
	text(
		address.includes('heating')
			? newer
			: address.includes('lockers')
				? { ...lockers, version: '1.3.0', code: 'exports.lockers = { …, }' }
				: library
	);
