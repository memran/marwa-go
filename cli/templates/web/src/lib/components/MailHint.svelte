<script lang="ts">
	// Tells developers where mails are while there is no mail server.
	import { get } from '#lib/api.ts';
	let logged = $state(false);
	get('/auth/settings').then((s) => (logged = s.mail_logged), () => {});
</script>

{#if logged}<p class="rounded-md bg-warning/15 px-3 py-2 text-warning-ink">This server has no mail server yet. The link is in the log of the application, where it runs.</p>{/if}
