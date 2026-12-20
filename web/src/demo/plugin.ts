import type { IncomingMessage, ServerResponse } from 'node:http';
import type { Connect, Plugin } from 'vite';
import { createDemo } from './server.ts';

/**
 * Answers /api from memory, so the console runs without a server. FIRSTLINE_DEMO_STILL=1 stops
 * anything from happening by itself, for screenshots.
 */
export function demoApi(): Plugin {
	const demo = createDemo({ lively: !process.env['FIRSTLINE_DEMO_STILL'] });

	const middleware: Connect.NextHandleFunction = (req, res, next) => {
		const url = req.url ?? '/';
		if (url === '/') {
			res.writeHead(302, { location: '/app/' }).end();
			return;
		}
		if (!url.startsWith('/api/')) {
			next();
			return;
		}
		answer(req, res).catch(next);
	};

	async function answer(req: IncomingMessage, res: ServerResponse) {
		const chunks: Buffer[] = [];
		for await (const chunk of req) chunks.push(chunk as Buffer);
		const body = Buffer.concat(chunks);
		const gone = new AbortController();
		res.on('close', () => gone.abort());

		const response = await demo.fetch(
			new Request(`http://${req.headers.host ?? 'localhost'}${req.url}`, {
				method: req.method ?? 'GET',
				headers: Object.entries(req.headers).flatMap(([name, value]) =>
					value === undefined ? [] : [[name, String(value)] as [string, string]]
				),
				signal: gone.signal,
				...(body.length && { body })
			})
		);
		res.writeHead(response.status, Object.fromEntries(response.headers));
		if (!response.body) {
			res.end();
			return;
		}
		res.flushHeaders();
		for await (const chunk of response.body) res.write(chunk);
		res.end();
	}

	return {
		name: 'firstline-demo',
		configureServer: ({ middlewares }) => void middlewares.use(middleware),
		configurePreviewServer: ({ middlewares }) => void middlewares.use(middleware)
	};
}
