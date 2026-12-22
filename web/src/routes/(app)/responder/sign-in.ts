import type { ResponderStatus } from '#lib/api/index.ts';

type Engine = ResponderStatus['engines'][number];

/** What to say after someone signs an engine in to an account on the server and asks whether it worked. */
export function signInResult(engine: Engine | undefined, title: string, account: string): { ok: boolean; text: string } {
	if (!engine?.installed) return { ok: false, text: `${title} isn't installed, so it can't be signed in yet.` };
	if (engine.signInMethod === 'api_key')
		return { ok: false, text: `${title} uses the stored API key, so this can't tell whether the account is signed in.` };
	if (engine.signedIn)
		return { ok: true, text: `${title} is signed in to ${account}. Ask for a test reply to be sure it works.` };
	return {
		ok: false,
		text: engine.problem || `${title} isn't signed in yet. Run the command, paste the code back, and check again.`
	};
}
