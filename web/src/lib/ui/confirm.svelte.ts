export interface Confirmation {
	/** What will happen, as a question: "Revoke the runner on vega?" */
	title: string;
	/** What follows from it that isn't obvious, and whether it can be undone. */
	body?: string;
	/** Separate consequences, when there are several. */
	effects?: string[];
	/** The button, repeating the verb: "Revoke runner". Never "OK" or "Yes". */
	action: string;
	/** For anything that can't be undone or that people outside would notice. */
	danger?: boolean;
	/** Does the work while the dialog stays open, so a failure can be read and tried again. */
	run?: () => Promise<unknown>;
}

class Confirm {
	current = $state.raw<Confirmation>();
	#answer: ((yes: boolean) => void) | undefined;

	ask(confirmation: Confirmation): Promise<boolean> {
		this.#answer?.(false);
		this.current = { ...confirmation }; // A copy, so that asking twice with the same object is two questions.
		return new Promise((resolve) => (this.#answer = resolve));
	}

	/** Answers `confirmation`, unless another one has taken its place since. */
	settle(confirmation: Confirmation | undefined, yes: boolean) {
		if (this.current !== confirmation) return;
		this.#answer?.(yes);
		this.#answer = undefined;
		this.current = undefined;
	}
}

export const confirmation = new Confirm();

/**
 * Asks before something consequential. Resolves to whether it went ahead.
 *
 *     await confirm({
 *       title: `Delete the rota ${rota.name}?`,
 *       body: 'Escalation steps that use it will have nobody to page.',
 *       action: 'Delete rota',
 *       danger: true,
 *       run: () => call(api.DELETE('/api/v1/rotas/{id}', { params: { path: { id: rota.id } } }))
 *     });
 */
export const confirm = (c: Confirmation) => confirmation.ask(c);
