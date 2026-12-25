<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { post, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Gate from '#lib/components/Gate.svelte';
	import { load } from '#lib/session.svelte.ts';
	import { toast } from '#lib/ui.svelte.ts';
	let value = $state<Row>({ password: '' });
	async function reset(v: Row) {
		await post('/auth/reset', { token: page.url.searchParams.get('token') ?? '', password: v.password });
		toast('Your password is changed. Sign in with it.');
		await load(); // all sessions have ended
		goto('/login', { replaceState: true });
	}
</script>

<Gate title="Choose a new password" about="You will be signed out everywhere.">
	<Form fields={[{ name: 'password', label: 'New password', type: 'password', required: true, min: 12, autocomplete: 'new-password', hint: 'At least 12 characters' }]} bind:value submit={reset} action="Change password" wide />
	{#snippet below()}<a class="link" href="/forgot">Ask for another link</a>{/snippet}
</Gate>
