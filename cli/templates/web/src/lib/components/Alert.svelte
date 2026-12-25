<script lang="ts">
	let { text }: { text: string } = $props();
</script>

{#if text}<p role="alert" class="rounded-md bg-critical/10 px-3 py-2 text-critical-ink">{text}</p>{/if}
