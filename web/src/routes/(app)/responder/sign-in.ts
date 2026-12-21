import type { ResponderStatus } from '#lib/api/index.ts';

type Engine = ResponderStatus['engines'][number];

/** What to say after someone signs Claude Code in to an account on the server and asks whether it worked. */
export function signInResult(engine: Engine | undefined): { ok: boolean; text: string } {
	if (!engine?.installed) return { ok: false, text: "Claude Code isn't installed, so it can't be signed in yet." };
	if (engine.signInMethod === 'api_key')
		return { ok: false, text: "Claude Code uses the stored API key, so this can't tell whether the account is signed in." };
	if (engine.signedIn)
		return { ok: true, text: 'Claude Code is signed in to a Claude account. Ask for a test reply to be sure it works.' };
	return {
		ok: false,
		text: engine.problem || "Claude Code isn't signed in yet. Run the command, paste the code back, and check again."
	};
}
