<script lang="ts">
	let { tabs, value = $bindable() }: { tabs: [string, string][]; value: string } = $props();
</script>

<div class="mb-4 flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line" role="tablist">
	{#each tabs as [v, text] (v)}
		<button type="button" role="tab" aria-selected={v === value} class="-mb-px border-b-2 px-3 py-2 font-medium whitespace-nowrap {v === value ? 'border-accent text-ink' : 'border-transparent text-muted hover:text-ink'}" onclick={() => (value = v)}>{text}</button>
	{/each}
</div>
