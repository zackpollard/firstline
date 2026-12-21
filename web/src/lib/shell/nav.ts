import Brain from '@lucide/svelte/icons/brain';
import type { Component } from 'svelte';
import BookOpen from '@lucide/svelte/icons/book-open';
import Bot from '@lucide/svelte/icons/bot';
import Boxes from '@lucide/svelte/icons/boxes';
import Construction from '@lucide/svelte/icons/construction';
import LayoutGrid from '@lucide/svelte/icons/layout-grid';
import PhoneCall from '@lucide/svelte/icons/phone-call';
import Radio from '@lucide/svelte/icons/radio';
import Settings from '@lucide/svelte/icons/settings';
import Siren from '@lucide/svelte/icons/siren';
import { resolve } from '$app/paths';

export interface NavItem {
	id:
		| 'overview'
		| 'incidents'
		| 'components'
		| 'signals'
		| 'maintenance'
		| 'on-call'
		| 'responder'
		| 'runbooks'
		| 'memory'
		| 'settings';
	label: string;
	href: string;
	icon: Component<{ class?: string }>;
}

export const nav: readonly NavItem[] = [
	{ id: 'overview', label: 'Overview', href: resolve(''), icon: LayoutGrid },
	{ id: 'incidents', label: 'Incidents', href: resolve('incidents'), icon: Siren },
	{ id: 'components', label: 'Components', href: resolve('components'), icon: Boxes },
	{ id: 'signals', label: 'Signals', href: resolve('signals'), icon: Radio },
	{ id: 'maintenance', label: 'Maintenance', href: resolve('maintenance'), icon: Construction },
	{ id: 'on-call', label: 'On call', href: resolve('on-call'), icon: PhoneCall },
	{ id: 'responder', label: 'Responder', href: resolve('responder'), icon: Bot },
	{ id: 'runbooks', label: 'Runbooks', href: resolve('runbooks'), icon: BookOpen },
	{ id: 'memory', label: 'Memory', href: resolve('memory'), icon: Brain },
	{ id: 'settings', label: 'Settings', href: resolve('settings'), icon: Settings }
];

/** What fits in the bar on phones. The rest is behind "More". */
export const barItems: readonly NavItem['id'][] = ['overview', 'incidents', 'components', 'on-call'];

export function isCurrent(item: NavItem, pathname: string): boolean {
	const path = pathname.replace(/\/$/, '');
	const home = item.href.replace(/\/$/, '');
	return item.id === 'overview' ? path === home : path === home || path.startsWith(`${home}/`);
}
