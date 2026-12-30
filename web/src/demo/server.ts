import openapi from '../../openapi.json' with { type: 'json' };
import type { User } from './db.ts';
import { sha256 } from './helpers.ts';
import { handlers, type Operation } from './operations.ts';
import { catalogOf } from './plugins.ts';
import { forgetResponder } from './people.ts';
import { confirming, type Sent } from './signed.ts';
import { tellStory } from './story.ts';
import { inServerWords, problems } from './validate.ts';
import { Refusal, World } from './world.ts';

const COOKIE = 'firstline_demo';
const ranks = { viewer: 1, responder: 2, admin: 3 };

interface Route {
	operation: Operation;
	method: string;
	pattern: RegExp;
	params: string[];
	/** Query parameters that can be there more than once. */
	lists: string[];
	needs: keyof typeof ranks | undefined;
	bodySchema: string | undefined;
	bodyRequired: boolean;
	takesFile: boolean;
	empty: boolean;
	needsVersion: boolean;
	summary: string;
	asks: Sent['asks'];
}

/** The routing table comes from openapi.json, like everything else about the API's shape. */
export const routes: Route[] = Object.entries(openapi.paths).flatMap(([path, methods]) =>
	Object.entries(
		methods as Record<
			string,
			{
				operationId: string;
				summary: string;
				description?: string;
				parameters?: { name: string; required?: boolean; explode?: boolean }[];
				requestBody?: { required?: boolean; content?: object };
				responses: object;
			}
		>
	).map(([method, operation]) => {
		const params = [...path.matchAll(/\{(\w+)\}/g)].map((m) => m[1]!);
		const takesFile = 'application/octet-stream' in (operation.requestBody?.content ?? {});
		const escaped = path.replaceAll('/', '~1').replaceAll('{', '%7B').replaceAll('}', '%7D');
		return {
			operation: operation.operationId as Operation,
			method: method.toUpperCase(),
			pattern: new RegExp(`^${path.replace(/\{\w+\}/g, '([^/]+)')}$`),
			params,
			lists: (operation.parameters ?? []).filter((p) => p.explode).map((p) => p.name),
			needs: /Needs the (\w+) role/.exec(operation.description ?? '')?.[1] as Route['needs'],
			bodySchema:
				operation.requestBody && !takesFile
					? `/paths/${escaped}/${method}/requestBody/content/application~1json/schema`
					: undefined,
			bodyRequired: operation.requestBody?.required === true,
			takesFile,
			empty: '204' in operation.responses,
			needsVersion: !!operation.parameters?.some((p) => p.name === 'If-Match' && p.required),
			summary: operation.summary,
			asks: /Asks for your passkey/.test(operation.description ?? '')
				? 'always'
				: /ask for the passkey/.test(operation.description ?? '')
					? 'on'
					: undefined
		};
	})
);

/**
 * The API in memory. `fetch` takes standard requests, so tests use it directly and Vite serves it.
 * Everyone shares one world; a cookie says who each browser is. Without one it's the admin.
 */
export function createDemo({ lively = false } = {}) {
	const world = new World();
	let story = tellStory(world, lively);
	const act = handlers(world, {
		approved: (id) => story.approved(id),
		rejected: (id, comment) => story.rejected(id, comment),
		answered: (id) => story.answered(id),
		spokenTo: (id) => story.spokenTo(id),
		opened: (id) => story.opened(id)
	});
	const confirmed = confirming(world);
	const expiring = setInterval(() => world.tick(), 2_000);
	let cutUntil = 0;
	const streams = new Set<() => void>();

	async function fetch(request: globalThis.Request): Promise<Response> {
		const url = new URL(request.url);
		if (url.pathname.startsWith('/api/demo/')) return control(url);
		if (Date.now() < cutUntil) return new Response('Bad gateway', { status: 502, headers: { 'content-type': 'text/plain' } });
		world.tick();
		const user = signedIn(request);
		if (url.pathname === '/api/v1/stream') return user ? stream(request) : problem(new Refusal(401, 'sign in first'));
		try {
			return await answer(request, url, user);
		} catch (error) {
			if (error instanceof Refusal) return problem(error);
			console.error(error);
			return problem(new Refusal(500, 'something went wrong; the server log has the details'));
		}
	}

	const versionOf = async (said: string) => `"${await sha256(said)}"`;
	const repository = (id?: string) => world.db.repositories.find((r) => r.id === id);
	/** What has a version, so that nobody overwrites what someone else has just saved. */
	const versionedBy: Partial<Record<Operation, (id?: string) => unknown>> = {
		getRequests: () => catalogOf(world),
		putRequests: () => catalogOf(world),
		getGitHubApp: () => world.db.githubApp,
		disconnectGitHubApp: () => world.db.githubApp,
		installGitHubApp: () => world.db.githubApp,
		createRepository: repository,
		getRepository: repository,
		updateRepository: repository,
		listPolicyRules: () => world.db.policyRules,
		replacePolicyRules: () => world.db.policyRules,
		listCheckRules: () => world.db.checkRules,
		replaceCheckRules: () => world.db.checkRules
	};

	async function answer(request: globalThis.Request, url: URL, user: User | undefined): Promise<Response> {
		const route = routes.find((r) => r.method === request.method && r.pattern.test(url.pathname));
		if (!route) throw new Refusal(404, 'not found');
		if (route.needs) {
			if (!user) throw new Refusal(401, 'sign in first');
			if (ranks[user.role] < ranks[route.needs]) throw new Refusal(403, `this needs the ${route.needs} role`);
		}

		// Whatever isn't JSON is a file, and what's in it doesn't matter here.
		const text = route.takesFile ? '' : await request.text();
		const body: unknown = text ? JSON.parse(text) : undefined;
		if (route.bodySchema && (body !== undefined || route.bodyRequired)) {
			const errors = problems(route.bodySchema, body).map(inServerWords);
			if (errors.length)
				return Response.json(
					{ title: 'Unprocessable Entity', status: 422, detail: 'validation failed', errors },
					{ status: 422, headers: { 'content-type': 'application/problem+json' } }
				);
		}

		const found = route.pattern.exec(url.pathname)!.slice(1).map(decodeURIComponent);
		const path = Object.fromEntries(route.params.map((name, i) => [name, found[i]]));
		const query = Object.fromEntries(
			[...url.searchParams].map(([name, value]) => [
				name,
				value === 'true' ? true : /^\d+$/.test(value) && name !== 'search' ? Number(value) : value
			])
		);
		for (const name of route.lists) if (name in query) Object.assign(query, { [name]: url.searchParams.getAll(name) });
		if (route.method !== 'GET' && url.pathname.startsWith('/api/v1/incidents/') && route.operation !== 'separateIncident') {
			const { mergedInto } = world.incident(path['id']!);
			if (mergedInto) throw new Refusal(409, `This was merged into #${mergedInto.number}.`);
		}
		const current = versionedBy[route.operation];
		const based = request.headers.get('if-match');
		if (route.needsVersion && !based) throw new Refusal(422, 'required header parameter is missing');
		const seen = current && JSON.stringify(current(path['id']));
		if (
			seen &&
			based &&
			(route.method === 'PUT' || route.operation === 'installGitHubApp' || route.operation === 'disconnectGitHubApp')
		) {
			// Hashing takes a moment, in which someone else may save. From here to the write nothing waits.
			if (based !== (await versionOf(seen)) || seen !== JSON.stringify(current(path['id'])))
				throw new Refusal(
					409,
					path['id']
						? "The repository's settings have changed. Reload them before saving."
						: 'The rules have changed. Reload them before saving.'
				);
		}

		const { method, summary, asks } = route;
		const asked = {
			method,
			summary,
			asks,
			operation: route.operation,
			path: url.pathname,
			params: path,
			body,
			origin: url.origin
		};
		// Handlers read it before they wait for anything.
		world.confirmed = user && confirmed({ ...asked, user, answer: request.headers.get('firstline-passkey') });
		const answering = (act[route.operation] as (request: object) => unknown)({ path, query, body, user, origin: url.origin });
		world.confirmed = undefined;
		const result = await answering;

		const headers = new Headers();
		const said = JSON.stringify(result);
		if (current) headers.set('etag', await versionOf(said));
		if (['login', 'loginWithPasskey', 'setup'].includes(route.operation))
			headers.set('set-cookie', `${COOKIE}=${(result as User).id}; Path=/; SameSite=Lax`);
		if (route.operation === 'logout') headers.set('set-cookie', `${COOKIE}=out; Path=/; SameSite=Lax`);
		if (route.empty) return new Response(null, { status: 204, headers });
		headers.set('content-type', 'application/json');
		return new Response(said, { headers });
	}

	function signedIn(request: globalThis.Request): User | undefined {
		if (world.db.setupNeeded) return undefined;
		const id = new RegExp(`${COOKIE}=([^;]+)`).exec(request.headers.get('cookie') ?? '')?.[1] ?? 'usr_priya';
		return world.db.users.find((u) => u.id === id && !u.disabled);
	}

	function stream(request: globalThis.Request): Response {
		const lastSeen = request.headers.get('last-event-id');
		const text = new TextEncoder();
		const body = new ReadableStream<Uint8Array>({
			start(controller) {
				const send = (chunk: string) => controller.enqueue(text.encode(chunk));
				send('retry: 1000\n\n');
				const unsubscribe = world.subscribe(lastSeen ? Number(lastSeen) : undefined, (event) =>
					send(`id: ${event.seq}\nevent: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`)
				);
				const alive = setInterval(() => send(': still here\n\n'), 15_000);
				const end = () => {
					if (!streams.delete(end)) return;
					clearInterval(alive);
					unsubscribe();
					controller.close();
				};
				streams.add(end);
				request.signal.addEventListener('abort', end);
			}
		});
		return new Response(body, { headers: { 'content-type': 'text/event-stream', 'cache-control': 'no-store' } });
	}

	function stop() {
		clearInterval(expiring);
		story.stop();
	}

	/** Switches for developers, used by the demo menu: who to be, and what to break. */
	function control(url: URL): Response {
		const [, , , action, value] = url.pathname.split('/');
		const headers = new Headers();
		switch (action) {
			case 'as':
				headers.set('set-cookie', `${COOKIE}=${value}; Path=/; SameSite=Lax`);
				break;
			case 'setup':
				story.stop();
				world.startFresh();
				break;
			case 'cut':
				cutUntil = Date.now() + Number(value) * 1000;
				for (const end of [...streams]) end();
				break;
			case 'responder-off': {
				const offAt = world.now();
				world.db.responder = {
					...world.db.responder,
					ready: false,
					running: 0,
					offAt,
					problem: `The responder was switched off from the command line at ${offAt}. Run firstline responder on to turn it back on.`
				};
				world.publish('settings.changed');
				break;
			}
			case 'new-responder':
				forgetResponder(world);
				break;
			case 'config':
				world.db.configProblem = world.db.configProblem
					? ''
					: 'firstline.yaml: components[3].dependsOn: there is no component called "nas"';
				world.publish('settings.changed');
				break;
			case 'unreached':
				failPages(world);
				break;
			case 'reset':
				story.stop();
				world.reset();
				story = tellStory(world, lively);
				break;
			default:
				return new Response(null, { status: 404 });
		}
		return new Response(null, { status: 204, headers });
	}

	return { fetch, world, stop };
}

/** Every message about the open incidents fails, as when the internet is down or a channel's password has changed. */
function failPages(world: World) {
	for (const page of world.db.pages.filter((p) => p.status === 'active')) {
		const failed = { status: 'failed' as const, attempts: 4, sentAt: null, error: 'could not reach the provider' };
		world.patch(world.db.pages, page.id, { deliveries: (page.deliveries ?? []).map((d) => ({ ...d, ...failed })) });
		world.note(
			page.incidentId,
			'page',
			world.system,
			'Nobody could be paged',
			'Every message failed. The deliveries on this page say why. Firstline keeps trying every 2 minutes.',
			{ pageId: page.id }
		);
		world.publish('page.changed', page.incidentId, page.id);
	}
}

function problem({ status, message, field, way }: Refusal): Response {
	const detail = field ? `${field}: ${message}` : message;
	const errors = field ? [{ location: `body.${field}`, message }] : undefined;
	return Response.json(
		{ status, title: 'Error', detail, errors, ...way },
		{ status, headers: { 'content-type': 'application/problem+json' } }
	);
}
