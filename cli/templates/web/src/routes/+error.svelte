<script lang="ts">
	import { page } from '$app/state';
	import Head from '#lib/components/Head.svelte';
</script>

<Head title={page.status === 404 ? 'There is nothing at this address' : 'Something went wrong'} />
<p class="mb-4 text-muted">{page.status === 404 ? 'The page may have moved, or the link is wrong.' : page.error?.message}</p>
<a class="button" href="/">Go to the dashboard</a>
