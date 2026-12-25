<script lang="ts">
	import { page } from '$app/state';
	import { post } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Gate from '#lib/components/Gate.svelte';
	let done = $state(false);
	// Not by itself: mail programs open links to check them, which would use them up.
	async function confirm() {
		await post('/auth/verify', { token: page.url.searchParams.get('token') ?? '' });
		done = true;
	}
</script>

{#if done}
	<Gate title="Your address is confirmed" about="You can sign in now."><a class="button primary w-full" href="/login">Sign in</a></Gate>
{:else}
	<Gate title="Confirm your address">
		<Form fields={[]} value={{}} submit={confirm} action="Confirm" wide />
		{#snippet below()}Confirmed already? <a class="link" href="/login">Sign in</a>{/snippet}
	</Gate>
{/if}
