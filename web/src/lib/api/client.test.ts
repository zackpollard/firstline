import { afterEach, expect, it, vi } from 'vitest';
import { api, call, newSession, whenSignedOut } from './client.ts';

const signedOut = vi.fn();
whenSignedOut(signedOut);
afterEach(() => signedOut.mockReset());

const refusal = () =>
	Response.json({ detail: 'sign in first' }, { status: 401, headers: { 'content-type': 'application/problem+json' } });

it('reports the end of the session', async () => {
	vi.stubGlobal('fetch', () => Promise.resolve(refusal()));
	await expect(call(api.GET('/api/v1/users'))).rejects.toMatchObject({ status: 401, message: 'Sign in first.' });
	expect(signedOut).toHaveBeenCalledOnce();
});

it('ignores a late answer to a request from before signing in again', async () => {
	let answer = (_: Response) => {};
	vi.stubGlobal('fetch', () => new Promise<Response>((resolve) => (answer = resolve)));
	const late = call(api.GET('/api/v1/users'));
	await vi.waitFor(() => expect(answer.length).toBe(1));
	newSession();
	answer(refusal());
	await expect(late).rejects.toMatchObject({ status: 401 });
	expect(signedOut).not.toHaveBeenCalled();
});

it('leaves a wrong password to the login form', async () => {
	vi.stubGlobal('fetch', () => Promise.resolve(refusal()));
	await expect(call(api.POST('/api/v1/auth/login', { body: { email: 'a', password: 'b' } }))).rejects.toMatchObject({
		status: 401
	});
	expect(signedOut).not.toHaveBeenCalled();
});

it('says in words that the server is out of reach', async () => {
	vi.stubGlobal('fetch', () => Promise.reject(new TypeError('Failed to fetch')));
	await expect(call(api.GET('/api/v1/users'))).rejects.toMatchObject({
		status: 0,
		message: expect.stringContaining("Can't reach Firstline")
	});
});
