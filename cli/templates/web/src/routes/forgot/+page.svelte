<script lang="ts">
	import { post, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Gate from '#lib/components/Gate.svelte';
	import MailHint from '#lib/components/MailHint.svelte';
	let value = $state<Row>({ email: '' });
	let done = $state(false);
	async function ask(v: Row) {
		await post('/auth/forgot', v);
		done = true;
	}
</script>

{#snippet below()}<a class="link" href="/login">Back to sign in</a>{/snippet}
{#if done}
	<Gate title="Check your mail" about="If there is an account for {value.email}, it gets a link that works for an hour." {below}><MailHint /></Gate>
{:else}
	<Gate title="Forgot your password?" about="We send you a link to choose a new one." {below}>
		<Form fields={[{ name: 'email', label: 'Email address', type: 'email', required: true, autocomplete: 'username' }]} bind:value submit={ask} action="Send the link" wide />
	</Gate>
{/if}
