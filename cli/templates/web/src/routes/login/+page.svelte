<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { ApiError, get, post, type Row } from '#lib/api.ts';
	import Form, { type Field } from '#lib/components/Form.svelte';
	import Gate from '#lib/components/Gate.svelte';
	import { load, session } from '#lib/session.svelte.ts';
	import { about } from '#lib/site.ts';
	let value = $state<Row>({ email: '', password: '', code: '' });
	let second = $state(false); // the password was right; a code is needed
	let registration = $state(false);
	get('/auth/settings').then((s) => (registration = s.registration), () => {});

	$effect(() => {
		if (!session.me) return;
		const to = page.url.searchParams.get('to') ?? '/';
		goto(/^\/(?![/\\])/.test(to) ? to : '/', { replaceState: true }); // only to this site
	});
	async function signIn(v: Row) {
		try {
			await post('/auth/login', v);
			await load();
		} catch (x) {
			value.code = '';
			if (!(x instanceof ApiError && x.code === 'code_required')) throw x;
			second = true;
		}
	}
	const first: Field[] = [
		{ name: 'email', label: 'Email address', type: 'email', required: true, autocomplete: 'username' },
		{ name: 'password', label: 'Password', type: 'password', required: true, autocomplete: 'current-password' }
	];
	const code: Field[] = [{ name: 'code', label: 'Code', required: true, autocomplete: 'one-time-code', hint: 'The 6 digits from your authenticator app, or one of your recovery codes' }];
</script>

<Gate title="Sign in" {about}>
	{#if second}
		<Form fields={code} bind:value submit={signIn} action="Sign in" wide />
		<button type="button" class="link" onclick={() => ((second = false), (value.password = ''))}>Use another account</button>
	{:else}
		<Form fields={first} bind:value submit={signIn} action="Sign in" wide />
		<a class="link" href="/forgot">Forgot your password?</a>
	{/if}
	{#snippet below()}{#if registration}New here? <a class="link" href="/register">Create an account</a>{/if}{/snippet}
</Gate>
