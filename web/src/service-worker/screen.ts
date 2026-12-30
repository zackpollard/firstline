import { answerFor, type Outcome } from './acknowledge.ts';
import { aboutOf, arrive, type Alert } from './notification.ts';

/** The part of the browser that has the notifications. */
type Screen = Pick<ServiceWorkerRegistration, 'getNotifications' | 'showNotification'>;

/**
 * Looks at what's shown about an incident and changes it, while nobody else does. A phone that wakes up can get two
 * pages in the same moment, and the older one mustn't take the place of the newer one.
 */
const alone = (alert: Alert, work: () => Promise<void>) => navigator.locks.request(`page ${aboutOf(alert)}`, work);

const shownAbout = (screen: Screen, alert: Alert) => screen.getNotifications({ tag: aboutOf(alert) }).catch(() => []);

/** Shows a message that arrived. */
export const put = (screen: Screen, alert: Alert) =>
	alone(alert, async () => {
		const { title, options } = arrive(alert, await shownAbout(screen, alert));
		await screen.showNotification(title, options);
	});

/** Shows what became of a press on “Acknowledge”. */
export const settle = (screen: Screen, alert: Alert, outcome: Outcome) =>
	alone(alert, async () => {
		const failed = outcome.does === 'show' || outcome.does === 'again';
		// Its notification went with the press, so this one came while that waited. It has its own sound and button.
		if (failed && (await shownAbout(screen, alert)).length) return;
		const { title, options } = answerFor(alert, outcome);
		await screen.showNotification(title, options);
	});
