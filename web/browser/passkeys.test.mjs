// Passkeys in a real Chrome against a real Firstline: node web/browser/passkeys.test.mjs <path of the binary>
//
// Chrome's own test device stands in for a phone. It can't show what a phone's prompt looks like, nor what Safari and
// Firefox do. internal/passkey/testdata has answers of real devices.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { createServer as serve, request } from 'node:http';
import { createServer } from 'node:https';
import { createServer as listen } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { after, before, test } from 'node:test';
import { start, until } from './chrome.mjs';

const binary = resolve(process.argv[2] ?? 'dist/firstline');
const folder = mkdtempSync(join(tmpdir(), 'firstline-browser-'));
const person = { name: 'Ada', email: 'ada@example.com', password: 'correct horse battery' };
const NAME = 'firstline.test';
const stop = [];
let chrome;

async function freePort() {
	const server = listen().listen(0, '127.0.0.1');
	await once(server, 'listening');
	const { port } = server.address();
	server.close();
	await once(server, 'close');
	return port;
}

/** Runs Firstline for an address, always with the same data. */
async function firstline(publicUrl, port) {
	const env = {
		PATH: process.env.PATH,
		FIRSTLINE_DATA_DIR: join(folder, 'data'),
		FIRSTLINE_LISTEN: `127.0.0.1:${port}`,
		FIRSTLINE_PUBLIC_URL: publicUrl,
		FIRSTLINE_SETUP_TOKEN: 'setup'
	};
	const server = spawn(binary, { env, stdio: ['ignore', 'pipe', 'pipe'] });
	let said = '';
	for (const stream of [server.stdout, server.stderr]) stream.on('data', (text) => (said += text));
	const end = async () => {
		if (server.exitCode !== null) return;
		server.kill();
		await once(server, 'exit');
	};
	stop.push(end);
	await until('Firstline', async () => (await fetch(`http://127.0.0.1:${port}/readyz`)).ok).catch((error) => {
		throw new Error(`${error.message}\n${said}`);
	});
	return end;
}

const signInWithPassword = async (page) => {
	await page.fill('input[type=email]', person.email);
	await page.fill('input[type=password]', person.password);
	await page.press('Sign in');
};
/** Has an agent ask for something that a person has to approve. Says where that waits, and how often it ran. */
async function wantsToRestart(page, address) {
	let ran = 0;
	const app = serve((_, answer) => answer.end(String(++ran))).listen(0, '127.0.0.1');
	await once(app, 'listening');
	stop.push(() => app.close());
	const post = async (path, body, method = 'POST') =>
		JSON.parse(
			await page.run(`(async () => {
				const before = await fetch('/api/v1${path}');
				const headers = { 'content-type': 'application/json', 'if-match': before.headers.get('etag') ?? '' };
				const answer = await fetch('/api/v1${path}', { method: '${method}', headers, body: ${JSON.stringify(JSON.stringify(body))} });
				return answer.ok ? answer.text() : Promise.reject(new Error(await answer.text()));
			})()`)
		);
	const url = `http://127.0.0.1:${app.address().port}/restart`;
	const restart = { name: 'restart', description: 'Restart the app', method: 'POST', url, class: 'operate', ask: 'policy' };
	await post('/requests', { requests: [restart], secrets: [], secretStores: [] }, 'PUT');
	const { secret } = await post('/tokens', { name: 'agent', scope: 'agent' });
	const { id, number } = await post('/incidents', { title: 'Photos are down', severity: 'minor' });
	const params = { name: 'request_restart', arguments: { reason: 'It hangs', incident: number } };
	const asked = await fetch(`${address}/mcp`, {
		method: 'POST',
		headers: {
			authorization: `Bearer ${secret}`,
			...{
				'content-type': 'application/json',
				accept: 'application/json, text/event-stream',
				'mcp-protocol-version': '2025-11-25'
			}
		},
		body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params })
	});
	assert.equal(asked.status, 200);
	return { place: `${address}/app/incidents/${id}#needs`, ran: () => ran, said: await asked.text() };
}
/** Whom the server thinks it is, which is what counts. */
const who = (page) => page.run(`fetch('/api/v1/me').then((r) => r.ok ? r.json() : {}).then((me) => me.user?.email ?? 'nobody')`);

before(async () => {
	mkdirSync(join(folder, 'chrome'));
	chrome = await start(join(folder, 'chrome'), `--host-resolver-rules=MAP ${NAME} 127.0.0.1`);
	stop.push(() => chrome.stop());
});
after(async () => {
	for (const end of stop.reverse()) await end();
	rmSync(folder, { recursive: true, force: true, maxRetries: 5 });
});

test('on this computer', async (t) => {
	const port = await freePort();
	const address = `http://localhost:${port}`;
	const end = await firstline(address, port);
	const setup = await fetch(`${address}/api/v1/auth/setup`, {
		method: 'POST',
		headers: { 'content-type': 'application/json', origin: address },
		body: JSON.stringify({ token: 'setup', ...person })
	});
	assert.equal(setup.status, 200, await setup.text());
	const page = await chrome.open();
	const device = await page.addDevice();

	await t.test('the sign-in says nothing about passkeys while nobody has one', async () => {
		await page.go(`${address}/app/me`);
		await page.sees('Sign in to Firstline');
		assert.equal(await page.says('passkey'), false);
	});

	await t.test('add one', async () => {
		await signInWithPassword(page);
		await page.sees("Where you're signed in");
		await page.press('Add a passkey');
		await page.sees('Passkey added');
		await page.sees('Synced by your password manager');
		assert.equal((await device.passkeys()).length, 1);
	});

	await t.test('the same device makes no second one', async () => {
		await page.press('Add another passkey');
		await page.sees('There is a passkey of yours on this device already.');
	});

	await t.test('sign in', async () => {
		await page.press('Sign out');
		await page.sees('Sign in to Firstline');
		assert.equal(await who(page), 'nobody');
		await page.go(`${address}/app/login?next=%2Fapp%2Fsettings%2Fpeople`);
		await page.press('Use a passkey');
		await page.sees('Password and 1 passkey');
		assert.equal(await who(page), person.email);
	});

	await t.test('cancel, and try again', async () => {
		await page.go(`${address}/app/me`);
		await page.press('Sign out');
		await page.sees('Use a passkey');
		await device.know(false);
		await page.press('Use a passkey');
		await page.sees("That didn't work. Try again, or sign in another way.");
		await page.sees('No passkey on this device?');
		assert.equal(await who(page), 'nobody');
		await device.know(true);
		await page.press('Use a passkey');
		await until('the sign-in', async () => (await who(page)) === person.email);
	});

	await t.test('turn on that approving asks for it, and approve', async () => {
		const { place, ran, said } = await wantsToRestart(page, address);
		await page.go(`${address}/app/me`);
		await page.press('Turn on');
		await page.sees('Pages reach you on your phone. Try your passkey there first.');
		await page.press('Turn on anyway');
		await page.sees('On. Not tried on a phone yet.');

		await page.go(place);
		await page.sees('request_restart').catch((error) => {
			throw new Error(`${said}\n${error.message}`);
		});
		await device.know(false);
		await page.press('Approve');
		await page.sees('Nothing was approved. Try again, or reject it.');
		assert.equal(ran(), 0);
		await device.know(true);
		await page.press('Approve');
		await page.sees('approved request_restart with their passkey');
		await until('the restart', () => ran() === 1);
	});

	await t.test('leave the prompt, and turn it off', async () => {
		await page.go(`${address}/app/me`);
		await device.touch(false);
		await page.press('Turn off');
		await page.sees('Ask for your passkey before you approve: off');
		await page.press('Cancel');
		await page.sees("Nothing was changed, because you didn't confirm it with your passkey.");
		await page.sees('On. Not tried on a phone yet.');
		await device.touch(true);
		await page.press('Turn off');
		await page.sees("Firstline doesn't ask for your passkey any more.");
	});

	await t.test('remove one, which signs out the other browsers', async () => {
		const other = await chrome.open();
		await other.go(`${address}/app/me`);
		// It hasn't used a passkey here, so there it's the last thing on the page.
		await other.sees('Sign in with a passkey');
		await signInWithPassword(other);
		await other.sees('Synced by your password manager');
		assert.equal(await who(other), person.email);

		const [{ credentialId }] = await device.passkeys();
		await page.go(`${address}/app/me`);
		await page.sees('Synced by your password manager');
		const name = await page.run(`document.querySelector('#passkeys li p').innerText`);
		await page.press(`Remove ${name}`);
		await page.press('Remove passkey');
		await page.sees('Passkey removed');
		assert.equal(await who(page), person.email);
		assert.equal(await who(other), 'nobody');
		// Chrome was told, so it stops offering it.
		await until('Chrome to forget it', async () => !(await device.passkeys()).some((it) => it.credentialId === credentialId));
		await page.press('Add a passkey');
		await page.sees('Passkey added');
	});
	await end();
});

test('behind a certificate that the browser warned about', async (t) => {
	const [port, tls] = [await freePort(), await freePort()];
	const address = `https://${NAME}:${tls}`;
	await firstline(address, port);
	const [key, cert] = [join(folder, 'key.pem'), join(folder, 'cert.pem')];
	const names = ['-subj', `/CN=${NAME}`, '-addext', `subjectAltName=DNS:${NAME}`];
	const curve = ['-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes'];
	execFileSync('openssl', ['req', '-x509', ...curve, '-days', '2', ...names, '-keyout', key, '-out', cert], { stdio: 'pipe' });
	const proxy = createServer({ key: readFileSync(key), cert: readFileSync(cert) }, (from, to) => {
		const { method, url: path, headers } = from;
		const onward = request({ host: '127.0.0.1', port, method, path, headers }, (answer) => {
			to.writeHead(answer.statusCode, answer.headers);
			answer.pipe(to);
		});
		onward.on('error', () => to.destroy());
		to.on('close', () => onward.destroy());
		from.pipe(onward);
	}).listen(tls, '127.0.0.1');
	stop.push(() => {
		proxy.closeAllConnections();
		proxy.close();
	});

	// Without the test device, which would take a passkey here and hide that Chrome refuses.
	const page = await chrome.open();
	await page.go(`${address}/app/me`);
	await until('the warning', () => page.run(`typeof certificateErrorPageController === 'object'`));
	await page.run('certificateErrorPageController.proceed()');
	await page.sees('Sign in to Firstline');

	await t.test('nobody can sign in with a passkey of the old address', async () => {
		assert.equal(await page.says('passkey'), false);
		await signInWithPassword(page);
		await page.sees("Made for localhost. Doesn't work here.");
	});

	await t.test('adding one says that it is the certificate', async () => {
		await page.press('Add another passkey');
		await page.sees("Your browser doesn't trust this page's certificate. Passkeys work once that's fixed.");
	});
});
