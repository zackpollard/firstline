import { createSubscriber } from 'svelte/reactivity';

/** The current time as reactive state. One timer serves every reader, and it stops with the last one. */
function ticker(everyMs: number) {
	const watch = createSubscriber((update) => {
		const timer = setInterval(update, everyMs);
		return () => clearInterval(timer);
	});
	return {
		get now() {
			watch();
			return Date.now();
		}
	};
}

/** For ages and deadlines in minutes. */
export const slowClock = ticker(10_000);
/** For durations that count up in seconds. Use it sparingly. */
export const fastClock = ticker(1_000);
