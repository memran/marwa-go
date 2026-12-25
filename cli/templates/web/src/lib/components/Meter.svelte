<script lang="ts">
	// How much of a limit is used. A negative limit is none.
	import { count } from '#lib/format.ts';
	let { label, used, limit }: { label: string; used: number; limit: number } = $props();
	const share = $derived(limit > 0 ? Math.min(1, used / limit) : used > 0 ? 1 : 0);
	const note = $derived(limit < 0 ? '' : used >= limit ? 'Limit reached' : share >= 0.8 ? 'Almost used up' : '');
</script>

<div>
	<div class="flex items-baseline justify-between gap-3"><span class="font-medium">{label}</span><span class="text-muted tabular-nums">{count(used)}{limit < 0 ? ', no limit' : ' of ' + count(limit)}</span></div>
	{#if limit >= 0}
		<div class="mt-1.5 h-2 overflow-hidden rounded-full bg-accent-soft" role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={limit} aria-valuenow={Math.min(used, limit)}>
			<div class="h-full rounded-full bg-accent" style:width="{share * 100}%"></div>
		</div>
	{/if}
	{#if note}<p class="mt-1 text-xs text-warning-ink">{note}</p>{/if}
</div>
