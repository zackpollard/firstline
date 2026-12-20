<script lang="ts">
	import LogOut from '@lucide/svelte/icons/log-out';
	import Monitor from '@lucide/svelte/icons/monitor';
	import Moon from '@lucide/svelte/icons/moon';
	import Sun from '@lucide/svelte/icons/sun';
	import User from '@lucide/svelte/icons/user';
	import ChevronsUpDown from '@lucide/svelte/icons/chevrons-up-down';
	import { resolve } from '$app/paths';
	import { session } from '#lib/session.svelte.ts';
	import { theme } from '#lib/theme.svelte.ts';
	import { Menu, type MenuItem } from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';

	const items = $derived<(MenuItem | 'line')[]>([
		{ label: 'Profile and paging', icon: User, href: resolve('me') },
		'line',
		{ label: 'Match the system', icon: Monitor, checked: theme.choice === 'system', run: () => theme.set('system') },
		{ label: 'Light', icon: Sun, checked: theme.choice === 'light', run: () => theme.set('light') },
		{ label: 'Dark', icon: Moon, checked: theme.choice === 'dark', run: () => theme.set('dark') },
		'line',
		{ label: 'Sign out', icon: LogOut, run: () => session.signOut() }
	]);
</script>

<Menu label="{session.user.name}, {labels.role[session.user.role]}, your account" {items} side="top" align="start">
	{#snippet trigger(props)}
		<button {...props} type="button" class="flex w-full items-center gap-3 rounded-md px-3 py-2 text-left hover:bg-hover">
			<span class="min-w-0 flex-1">
				<span class="block truncate font-semibold">{session.user.name}</span>
				<span class="block text-sm text-ink-2">{labels.role[session.user.role]}</span>
			</span>
			<ChevronsUpDown class="size-4 shrink-0 text-ink-2" />
		</button>
	{/snippet}
</Menu>
<!-- What to quote when something is wrong with Firstline itself. -->
<p class="truncate px-3 pt-1 text-sm text-ink-3">Firstline {session.me.version}</p>
