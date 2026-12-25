<script lang="ts">
	import { get, post, type Row } from '#lib/api.ts';
	import Form, { type Field } from '#lib/components/Form.svelte';
	import Gate from '#lib/components/Gate.svelte';
	import MailHint from '#lib/components/MailHint.svelte';
	let value = $state<Row>({ name: '', tenant: '', email: '', password: '' });
	let done = $state(false);
	let open = $state(true);
	get('/auth/settings').then((s) => (open = s.registration), () => {});
	const fields: Field[] = [
		{ name: 'name', label: 'Your name', required: true, autocomplete: 'name' },
		{ name: 'tenant', label: 'Organization', required: true, autocomplete: 'organization', hint: 'Your company or team; you can change it later' },
		{ name: 'email', label: 'Email address', type: 'email', required: true, autocomplete: 'username' },
		{ name: 'password', label: 'Password', type: 'password', required: true, min: 12, autocomplete: 'new-password', hint: 'At least 12 characters' }
	];
	async function register(v: Row) {
		await post('/auth/register', v);
		done = true;
	}
</script>

{#if done}
	<Gate title="Check your mail" about="We have sent a link to {value.email}. Open it to confirm your address, then sign in.">
		<MailHint />
		<button type="button" class="link" onclick={() => (done = false)}>No mail? Check the address and send it again</button>
	</Gate>
{:else if open}
	<Gate title="Create an account">
		<Form {fields} bind:value submit={register} action="Create account" wide />
		{#snippet below()}Have an account already? <a class="link" href="/login">Sign in</a>{/snippet}
	</Gate>
{:else}
	<Gate title="By invitation only" about="Ask somebody in your organization to invite you."><a class="button w-full" href="/login">Sign in</a></Gate>
{/if}
