import { get, post, whenSignedOut, type Row } from './api';

export const session = $state<{ me: Row | null; tenants: Row[]; ready: boolean }>({ me: null, tenants: [], ready: false });

whenSignedOut(() => (session.me = null));

/** Asks the server who is signed in, and where they are a member. */
export async function load() {
	try {
		const me = await get('/auth/me');
		session.tenants = await get('/tenants');
		session.me = me;
	} catch {
		session.me = null;
	}
	session.ready = true;
}

export async function signOut() {
	await post('/auth/logout').catch(() => {});
	session.me = null;
}

/** Works in another organization from now on. */
export async function switchTo(tenant: string) {
	await post('/tenants/' + tenant + '/switch');
	await load();
}

export const can = (permission?: string) => !permission || !!session.me?.permissions?.includes(permission);
