<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { ApiError, post, type Row } from '#lib/api.ts';
	import Form, { type Field } from '#lib/components/Form.svelte';
	import Gate from '#lib/components/Gate.svelte';
	import { load, session, signOut, switchTo } from '#lib/session.svelte.ts';
	import { toast } from '#lib/ui.svelte.ts';
	let value = $state<Row>({ name: '', password: '' });
	const token = page.url.searchParams.get('token') ?? '';
	const here = '/login?to=' + encodeURIComponent('/invite?token=' + token);
	const fields: Field[] = [
		{ name: 'name', label: 'Your name', required: true, autocomplete: 'name' },
		{ name: 'password', label: 'Choose a password', type: 'password', required: true, min: 12, autocomplete: 'new-password', hint: 'At least 12 characters' }
	];
	async function accept(v: Row) {
		const before = session.tenants.map((t) => t.id);
		try {
			await post('/invitations/accept', { token, ...v });
		} catch (x) {
			if (session.me && x instanceof ApiError && (x.code === 'login_required' || x.code === 'validation_failed')) throw new Error('This invitation is for another address. If it is yours, sign out first.');
			throw x;
		}
		if (!session.me) {
			toast('Welcome! Sign in with your new password.');
			return goto('/login', { replaceState: true });
		}
		await load();
		const joined = session.tenants.find((t) => !before.includes(t.id));
		if (joined) await switchTo(joined.id);
		toast('Welcome to ' + (joined?.name ?? 'the organization'));
		goto('/', { replaceState: true });
	}
</script>

{#if session.ready}
	{#if session.me}
		<Gate title="Accept the invitation" about="You are signed in as {session.me.email}.">
			<Form fields={[]} value={{}} submit={accept} action="Join" wide />
			<button type="button" class="link" onclick={signOut}>Not you? Sign out</button>
		</Gate>
	{:else}
		<Gate title="Accept the invitation" about="Create your account to join.">
			<Form {fields} bind:value submit={accept} action="Join" wide />
			{#snippet below()}Have an account already? <a class="link" href={here}>Sign in first</a>{/snippet}
		</Gate>
	{/if}
{/if}
