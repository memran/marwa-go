<script lang="ts">
	// The frame of the pages for people who are not signed in.
	import type { Snippet } from 'svelte';
	import { name } from '#lib/site.ts';
	let { title, about = '', children, below }: { title: string; about?: string; children: Snippet; below?: Snippet } = $props();
</script>

<svelte:head><title>{title} · {name}</title></svelte:head>
<main class="grid min-h-dvh place-items-center p-4">
	<div class="w-full max-w-sm">
		<div class="card space-y-4 p-7">
			<a href="/" class="flex items-center gap-2.5 font-semibold"><img src="/icon.svg" alt="" width="32" height="32" />{name}</a>
			<div><h1 class="text-xl font-semibold tracking-tight">{title}</h1>{#if about}<p class="mt-0.5 text-muted">{about}</p>{/if}</div>
			{@render children()}
		</div>
		{#if below}<p class="mt-4 text-center text-muted">{@render below()}</p>{/if}
	</div>
</main>
