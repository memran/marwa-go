<script lang="ts">
	import type { Snippet } from 'svelte';
	import { name } from '#lib/site.ts';
	let { title, about = '', children }: { title: string; about?: string; children?: Snippet } = $props();
</script>

<svelte:head><title>{title} · {name}</title></svelte:head>
<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
	<div>
		<h1 class="text-xl font-semibold tracking-tight">{title}</h1>
		{#if about}<p class="mt-0.5 max-w-3xl text-muted">{about}</p>{/if}
	</div>
	<div class="flex flex-wrap gap-2">{@render children?.()}</div>
</div>
