import { getContext, setContext, tick } from 'svelte';
import { SvelteMap, SvelteSet } from 'svelte/reactivity';
import { ApiError, explain } from '#lib/api/index.ts';

/** What the kit's components need of a form, whatever its values are. */
export interface FormView {
	readonly errors: Readonly<Record<string, string>>;
	readonly problem: (field: string) => string | undefined;
	readonly message: string | undefined;
	readonly signInAgain: boolean;
	readonly busy: boolean;
	readonly dirty: boolean;
	readonly shown: SvelteMap<string, string>;
	readonly unplaced: string[];
	readonly submit: () => Promise<boolean>;
}

type Send<V> = (values: V, changed: Partial<V>, was: V) => Promise<unknown>;

/**
 * The state of one form. `values` is bound to the inputs; `submit` sends it and sorts the server's
 * answer onto the fields. Give it to `<Form of={...}>`. What `send` gets is a copy, and counts as saved
 * once it worked. If the server makes something else of it, put that in there. `changed` is the part of it
 * that isn't as it was, for saving only that, and `was` is all of it as it was.
 *
 *     const rota = form({ name: '', shiftDays: 7 }, async (values) => {
 *       await call(api.POST('/api/v1/rotas', { body: values }));
 *       toast.ok('Rota added.');
 *     });
 */
export class FormState<V extends object> implements FormView {
	values = $state() as V;
	/** What's wrong with each field, by its path in the request body. */
	errors = $state.raw<Readonly<Record<string, string>>>({});
	/** What's wrong with the whole form. */
	message = $state<string>();
	/** Whether signing in again is all it takes. */
	signInAgain = $state(false);
	busy = $state(false);

	/** The fields that show their own errors, by the ID of the one on screen. The form shows the errors of any others. */
	readonly shown = new SvelteMap<string, string>();

	/** What was sent last, to tell which fields have changed since. */
	#sent: V | undefined;
	#saved = $state.raw('');
	#send: Send<V>;

	constructor(initial: V, send: Send<V>) {
		this.values = copyOf(initial);
		this.#saved = JSON.stringify(initial);
		this.#send = send;
	}

	get dirty(): boolean {
		return JSON.stringify(this.values) !== this.#saved;
	}

	/** What's wrong with one field. It goes away once the field changes, because it's about what was sent. */
	problem = (field: string): string | undefined => {
		const text = this.errors[field];
		if (!text || !this.#sent) return text;
		return JSON.stringify(valueAt(this.values, field)) === JSON.stringify(valueAt(this.#sent, field)) ? text : undefined;
	};

	/** Errors that no field on screen is showing. */
	get unplaced(): string[] {
		const shown = new Set(this.shown.values());
		return Object.entries(this.errors).flatMap(([field, text]) => (shown.has(field) ? [] : [`${field}: ${text}`]));
	}

	/** Sends the values. Returns whether it worked. */
	submit = async (): Promise<boolean> => {
		if (this.busy) return false;
		this.busy = true;
		this.errors = {};
		this.message = undefined;
		this.signInAgain = false;
		const values = $state.snapshot(this.values) as V;
		try {
			const was = JSON.parse(this.#saved) as V;
			await this.#send(values, changedIn(values, was), was);
			this.#saved = JSON.stringify(values);
			return true;
		} catch (error) {
			this.answered(values, error);
			return false;
		} finally {
			this.busy = false;
		}
	};

	/**
	 * Records what was sent and the error it answered, for a save and a try alike. The marks are judged
	 * against that send: a field that has changed since loses its own, because it was about what was sent.
	 */
	answered(values: V, error: unknown) {
		this.#sent = values;
		if (error instanceof ApiError) [this.errors, this.signInAgain] = [error.fields, error.signInAgain];
		this.message = explain(error);
	}

	/**
	 * Shows what's on the server by now, unless someone is changing it here. Call it from an effect, for a form that
	 * stays on screen: `$effect(() => page.follow(settings))`.
	 */
	follow(values: V) {
		if (!this.busy && !this.dirty && JSON.stringify(values) !== this.#saved) this.reset(values);
	}

	/** Starts over, with new values when something else was loaded. */
	reset(values: V) {
		this.values = copyOf(values);
		this.#saved = JSON.stringify(values);
		this.errors = {};
		this.message = undefined;
		this.signInAgain = false;
	}
}

/** A copy that's the form's own. What it's given may be reactive state, which structuredClone refuses. */
const copyOf = <V>(values: V) => $state.snapshot(values) as V;

/** The fields of a form whose value isn't what it was. */
function changedIn<V extends object>(now: V, was: V): Partial<V> {
	const fields = Object.entries(now).filter(([name, value]) => JSON.stringify(value) !== JSON.stringify(was[name as keyof V]));
	return Object.fromEntries(fields) as Partial<V>;
}

/** The value at a path such as `steps[0].waitMinutes`. */
function valueAt(values: unknown, path: string): unknown {
	let at = values;
	for (const step of path.split(/[.[\]]+/).filter(Boolean)) at = (at as Record<string, unknown> | null | undefined)?.[step];
	return at;
}

export function form<V extends object>(initial: V, send: Send<V>): FormState<V> {
	return new FormState(initial, send);
}

/** Moves the focus to the first field that's wrong, or to the form's message when no field shows one. */
export async function focusFirstWrong(form: HTMLElement | undefined): Promise<void> {
	await tick();
	const first = form?.querySelector<HTMLElement>('[aria-invalid="true"]');
	// A group marks itself, not its controls: the focus goes to its first control.
	const grouped = form?.querySelector<HTMLElement>('[data-invalid] input, [data-invalid] select, [data-invalid] textarea');
	(first ?? grouped ?? form?.querySelector<HTMLElement>('[data-form-message]'))?.focus();
}

/**
 * Throw this from a form's send function for checks the server can't make. Most forms don't need
 * it, because the server checks everything and its messages land on the right field.
 */
export function invalid(field: string, message: string): ApiError {
	return new ApiError(422, message, { [field]: message });
}

const FORM = Symbol('form');
const FIELD = Symbol('field');

export function provideForm(form: FormView | undefined) {
	setContext(FORM, form);
}
export function currentForm(): FormView | undefined {
	return getContext(FORM);
}

/** What a control needs from the `Field` around it. Every control in the kit spreads `attributes`. */
export interface FieldContext {
	readonly attributes: {
		id: string;
		'aria-describedby': string | undefined;
		'aria-invalid': true | undefined;
		'aria-required': true | undefined;
	};
}
/** Undefined shields controls that label themselves from the field around them. */
export function provideField(field: FieldContext | undefined) {
	setContext(FIELD, field);
}
export function currentField(): FieldContext | undefined {
	return getContext(FIELD);
}

export const controlStyle = [
	'w-full rounded-md border border-line-strong bg-surface px-3 text-ink placeholder:text-ink-3',
	'min-h-9.5 pointer-coarse:min-h-11 pointer-coarse:text-base',
	'hover:border-ink-3 focus:border-ink focus:outline-3 focus:outline-offset-0 focus:outline-call/45',
	'aria-invalid:border-bad aria-invalid:bg-bad-soft',
	// A group marks itself with data-invalid; its controls look wrong the same way.
	'[[data-invalid]_&]:border-bad [[data-invalid]_&]:bg-bad-soft',
	'disabled:bg-sunken disabled:text-ink-3 disabled:cursor-not-allowed [&:is(input,textarea):read-only]:bg-sunken'
].join(' ');
