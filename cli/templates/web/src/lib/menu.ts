import type { IconName } from './components/Icon.svelte';

export type Item = { to: string; text: string; icon: IconName; needs?: string; staff?: boolean };

/** The menu. People see only what their permissions ("needs") allow. */
export const menu: [string, Item[]][] = [
	[
		'',
		[
			{ to: '/', text: 'Dashboard', icon: 'home' }
			// marwa:menu
		]
	],
	[
		'Organization',
		[
			{ to: '/members', text: 'Members', icon: 'people', needs: 'members.read' },
			{ to: '/billing', text: 'Plan and usage', icon: 'wallet', needs: 'billing.read' },
			{ to: '/api-keys', text: 'API keys', icon: 'key', needs: 'keys.write' },
			{ to: '/webhooks', text: 'Webhooks', icon: 'plug', needs: 'webhooks.write' },
			{ to: '/audit-log', text: 'Audit log', icon: 'book', needs: 'audit.read' },
			{ to: '/settings', text: 'Settings', icon: 'gear', needs: 'tenant.write' }
		]
	],
	['Platform', [{ to: '/admin', text: 'All organizations', icon: 'shield', staff: true }]]
];
