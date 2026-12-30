// Drives the Chrome that's installed, over its DevTools protocol. A test needs a real browser only where it's
// about something that no imitation has, such as passkeys.
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync } from 'node:fs';
import { setTimeout as sleep } from 'node:timers/promises';

const installed = ['google-chrome', 'google-chrome-stable', 'chromium', 'chromium-browser'];

function find() {
	if (process.env.CHROME) return process.env.CHROME;
	const folders = (process.env.PATH ?? '').split(':');
	const found = installed.flatMap((name) => folders.map((folder) => `${folder}/${name}`)).find((path) => existsSync(path));
	if (!found) throw new Error('No Chrome found. Set CHROME to its path.');
	return found;
}

/** Asks until `check` says yes. What it throws counts as no. */
export async function until(what, check, seconds = 60) {
	const end = Date.now() + seconds * 1000;
	for (;;) {
		const answer = await Promise.resolve()
			.then(check)
			.catch(() => undefined);
		if (answer) return answer;
		if (Date.now() > end) throw new Error(`Waited ${seconds} seconds for ${what}`);
		await sleep(50);
	}
}

/** Starts a browser with its profile in `folder`, and nothing in it. */
export async function start(folder, ...flags) {
	const options = [
		...['--headless=new', '--remote-debugging-port=0', '--user-data-dir=profile', '--no-first-run', '--disable-gpu'],
		...['--disable-background-networking', '--disable-component-update', '--disable-sync', ...flags]
	];
	// It puts a socket into its temporary folder, and the path of one can only have about a hundred characters.
	const env = { ...process.env, TMPDIR: '.' };
	const chrome = spawn(find(), [...options, 'about:blank'], { cwd: folder, env, stdio: ['ignore', 'ignore', 'pipe'] });
	let said = '';
	chrome.stderr.on('data', (text) => (said += text));
	const address = await until('Chrome', () => {
		if (chrome.exitCode !== null) throw new Error('it ended');
		return /DevTools listening on (\S+)/.exec(said)?.[1];
	}).catch((error) => {
		chrome.kill('SIGKILL');
		throw new Error(`${error.message}\n${said}`);
	});

	const socket = new WebSocket(address);
	await once(socket, 'open');
	const waiting = new Map();
	socket.addEventListener('message', ({ data }) => {
		const { id, result, error } = JSON.parse(data);
		const { resolve, reject } = waiting.get(id) ?? {};
		waiting.delete(id);
		if (error) reject?.(new Error(error.message));
		else resolve?.(result);
	});
	let last = 0;
	const send = (method, params = {}, sessionId = undefined) =>
		new Promise((resolve, reject) => {
			waiting.set(++last, { resolve, reject });
			socket.send(JSON.stringify({ id: last, method, params, sessionId }));
		});

	return {
		open: async () => new Page(send, await tab(send)),
		async stop() {
			socket.close();
			chrome.kill();
			if (chrome.exitCode === null) await once(chrome, 'exit');
		}
	};
}

/** Each has cookies and storage of its own, like another browser. */
async function tab(send) {
	const { browserContextId } = await send('Target.createBrowserContext');
	const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
	const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
	return sessionId;
}

class Page {
	constructor(send, session) {
		this.send = (method, params) => send(method, params, session);
	}

	async go(url) {
		await this.send('Page.navigate', { url });
	}

	/** What an expression comes to, or a promise of it. */
	async run(expression) {
		const { result, exceptionDetails } = await this.send('Runtime.evaluate', {
			...{ expression, awaitPromise: true, returnByValue: true, userGesture: true }
		});
		if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
		return result.value;
	}

	async #until(what, expression) {
		try {
			return await until(what, () => this.run(expression));
		} catch (error) {
			const shown = await this.run('location.href + "\\n" + document.body.innerText').catch(() => 'nothing');
			throw new Error(`${error.message}. The page shows:\n${shown}`, { cause: error });
		}
	}

	/** Waits until the page says something. */
	sees(text) {
		return this.#until(`“${text}”`, `document.body.innerText.includes(${JSON.stringify(text)})`);
	}

	says(text) {
		return this.run(`document.body.innerText.includes(${JSON.stringify(text)})`);
	}

	/** Presses a button or follows a link, by its name. */
	async press(name) {
		const it = `[...document.querySelectorAll('button, a, summary')].find((it) =>
			(it.getAttribute('aria-label') ?? it.textContent).trim() === ${JSON.stringify(name)} && it.offsetParent)`;
		// Only once it stays where it is, because a dialog moves in.
		const place = `(async () => {
			const it = ${it};
			it.scrollIntoView({ block: 'center', behavior: 'instant' });
			const at = () => { const { x, y, width, height } = it.getBoundingClientRect(); return [x + width / 2, y + height / 2]; };
			const before = at();
			await new Promise((resolve) => setTimeout(resolve, 100));
			if (String(before) !== String(at())) return;
			window.missed = true;
			it.addEventListener('click', () => (window.missed = false), { once: true, capture: true });
			return before;
		})()`;
		// While a page loads, what comes in above can still push it away from the mouse.
		do {
			const [x, y] = await this.#until(`the button “${name}”`, place);
			for (const type of ['mousePressed', 'mouseReleased'])
				await this.send('Input.dispatchMouseEvent', { type, x, y, button: 'left', clickCount: 1 });
		} while (await this.run('window.missed'));
	}

	/** Fills in a field, by a selector. */
	async fill(selector, text) {
		const field = `document.querySelector(${JSON.stringify(selector)})`;
		await this.#until(selector, `${field} && (${field}.focus(), ${field}.select(), true)`);
		await this.send('Input.insertText', { text });
	}

	/** Gives the browser a phone or computer that keeps passkeys and knows its owner. */
	async addDevice(options = {}) {
		await this.send('WebAuthn.enable');
		const { authenticatorId } = await this.send('WebAuthn.addVirtualAuthenticator', {
			options: {
				...{ protocol: 'ctap2', ctap2Version: 'ctap2_1', transport: 'internal' },
				...{ hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
				...{ defaultBackupEligibility: true, defaultBackupState: true, ...options }
			}
		});
		return {
			/** Whether the finger is the right one. */
			know: (isUserVerified) => this.send('WebAuthn.setUserVerified', { authenticatorId, isUserVerified }),
			/** Whether somebody touches it. Until then the browser's prompt stays open. */
			touch: (enabled) => this.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId, enabled }),
			passkeys: async () => (await this.send('WebAuthn.getCredentials', { authenticatorId })).credentials
		};
	}
}
