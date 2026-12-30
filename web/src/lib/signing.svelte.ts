import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { Unsigned, whenAsked, type PasskeyAsk } from './api/index.ts';
import { explainPasskey, missing, sign, suggestOneHere } from './passkeys.ts';
import { session } from './session.svelte.ts';
import { toast } from './ui/toast.svelte.ts';

/** What the dialog shows, for a request whose text isn't on the page that sent it. */
interface Question {
	/** What they'd agree to, as Firstline says it. */
	action: string;
	/** Why it takes another press. Without one, the browser is asking right now. */
	problem?: string;
	/** Whether a device was tried and it didn't work. */
	tried?: boolean;
}

/** Asks for the passkey of somebody who turned that on, whenever the server wants it for a request. */
class Signer {
	current = $state.raw<Question>();
	#turn: Promise<unknown> = Promise.resolve();
	#press: ((go: boolean) => void) | undefined;
	#prompt: AbortController | undefined;

	/** One at a time, because a browser refuses a second prompt. */
	agree = (ask: PasskeyAsk, shown?: string): Promise<string> => {
		const turn = this.#turn.then(() => {
			const place = missing(session.me.passkeyAddress ?? '');
			if (place) throw new Unsigned(places[place](session.me.passkeyAddress));
			return shown === undefined ? this.#above(ask) : this.#atOnce(ask, shown);
		});
		this.#turn = turn.catch(() => undefined);
		return turn;
	};

	/** The page shows the text and the button. If either doesn't fit any more, that page has to say so. */
	async #atOnce(ask: PasskeyAsk, shown: string): Promise<string> {
		if (ask.action !== shown) throw new Unsigned('This changed while you were looking. Read it again.', ask.action);
		if (ask.why) throw new Unsigned(ask.why);
		try {
			return await this.#sign(ask);
		} catch (error) {
			throw new Unsigned(explainPasskey(error, 'Nothing was approved. Try again, or reject it.'), undefined, true);
		}
	}

	/** Shows the text in a dialog while the browser asks, and keeps it there until it works or they leave it. */
	async #above(ask: PasskeyAsk): Promise<string> {
		const { action } = ask;
		let [problem, tried] = [ask.why, false];
		try {
			for (;;) {
				if (problem) {
					const go = new Promise<boolean>((press) => (this.#press = press));
					this.current = { action, problem, tried };
					if (!(await go)) throw left();
				}
				this.current = { action };
				try {
					return await this.#sign(ask);
				} catch (error) {
					if (this.#prompt?.signal.aborted) throw left();
					[problem, tried] = [explainPasskey(error, "That didn't work. Try again."), true];
				}
			}
		} finally {
			this.current = undefined;
		}
	}

	async #sign(ask: PasskeyAsk): Promise<string> {
		this.#prompt = new AbortController();
		const { header, elsewhere } = await sign(ask, this.#prompt.signal);
		if (elsewhere) void suggestHere();
		return header;
	}

	again() {
		this.#press?.(true);
	}

	/** Leaves it, so the request that asked ends as refused. */
	cancel() {
		this.#prompt?.abort();
		this.#press?.(false);
	}
}

const left = () => new Unsigned("Nothing was changed, because you didn't confirm it with your passkey.");

const places = {
	address: (address = '') => `This needs your passkey, which only works at ${address}. Open Firstline there.`,
	app: () => "This needs your passkey, and this looks like a chat app's own browser. Open this page in yours.",
	browser: () => "This needs your passkey, and this browser can't use any. Another one can."
};

/** Suggests a passkey on this computer to somebody who used the one on their phone. Only once. */
export async function suggestHere() {
	if (!(await suggestOneHere())) return;
	toast.ok("Add a passkey on this computer, then you don't need your phone or key here.", {
		label: 'Add one',
		run: () => void goto(`${resolve('me')}#passkeys`)
	});
}

export const signer = new Signer();
whenAsked(signer.agree);
