export type ThemeChoice = 'system' | 'light' | 'dark';

const KEY = 'firstline-theme'; // Also read by static/theme.js before the first paint.

class Theme {
	choice = $state<ThemeChoice>(stored());

	set(choice: ThemeChoice) {
		this.choice = choice;
		try {
			if (choice === 'system') localStorage.removeItem(KEY);
			else localStorage.setItem(KEY, choice);
		} catch {
			// Storage is blocked. The choice still holds until the page is reloaded.
		}
		this.apply();
	}

	apply() {
		const dark = this.choice === 'system' ? matchMedia('(prefers-color-scheme: dark)').matches : this.choice === 'dark';
		document.documentElement.dataset['theme'] = dark ? 'dark' : 'light';
	}

	/** Follows the system while that's the choice. Returns a function that stops. */
	follow(): () => void {
		const query = matchMedia('(prefers-color-scheme: dark)');
		const apply = () => this.apply();
		query.addEventListener('change', apply);
		return () => query.removeEventListener('change', apply);
	}
}

function stored(): ThemeChoice {
	try {
		const value = localStorage.getItem(KEY);
		return value === 'light' || value === 'dark' ? value : 'system';
	} catch {
		return 'system';
	}
}

export const theme = new Theme();
