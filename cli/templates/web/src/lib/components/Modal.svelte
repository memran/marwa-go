<script lang="ts">
	import type { Snippet } from 'svelte';
	import Icon from './Icon.svelte';
	let { title, onclose, wide = false, children }: { title: string; onclose: () => void; wide?: boolean; children: Snippet } = $props();
	const show = (d: HTMLDialogElement) => {
		d.showModal();
		return () => d.close();
	};
	// Closing the window of a file input without a choice is a cancel event too,
	// and it bubbles up to here.
	function cancel(e: Event) {
		if (e.target !== e.currentTarget) return;
		e.preventDefault();
		onclose();
	}
</script>

<dialog {@attach show} oncancel={cancel} aria-label={title} class="card w-[calc(100vw-1.5rem)] max-h-[calc(100dvh-1.5rem)] overflow-y-auto shadow-xl {wide ? 'max-w-5xl' : 'max-w-2xl'}">
	<header class="sticky top-0 z-10 flex items-center justify-between border-b border-line bg-surface px-5 py-3">
		<h2 class="text-base font-semibold">{title}</h2>
		<button type="button" class="rounded p-1 text-muted hover:text-ink" onclick={onclose} aria-label="Close"><Icon name="close" /></button>
	</header>
	<div class="p-5">{@render children()}</div>
</dialog>
