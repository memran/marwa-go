<script lang="ts" module>
	import type { Row } from '#lib/api.ts';
	export type Column = {
		key: string;
		label: string;
		kind?: 'time' | 'day' | 'badge' | 'words' | 'mono';
		text?: (r: Row) => string; // instead of the value
		wide?: boolean; // shown on wide screens only
	};
</script>

<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import { get } from '#lib/api.ts';
	import { day, time, words } from '#lib/format.ts';
	import Alert from './Alert.svelte';
	import Badge from './Badge.svelte';

	let {
		path,
		columns,
		query = {},
		more,
		size = 50,
		empty = 'Nothing here yet.',
		actions
	}: {
		path: string;
		columns: Column[];
		query?: Row;
		more?: 'after' | 'before'; // parameter that takes the ID of the last row, if the list has pages
		size?: number; // of a page
		empty?: string;
		actions?: Snippet<[Row]>;
	} = $props();

	let rows = $state.raw<Row[] | null>(null);
	let full = $state(false); // the last page was, so there may be another one
	let error = $state('');
	let loading = $state(false);
	let run = 0;

	async function fetchPage(last?: Row) {
		const mine = ++run;
		loading = true;
		try {
			const list: Row[] = await get(path, more ? { ...query, limit: size, [more]: last?.id } : query);
			if (mine !== run) return;
			rows = last ? [...(rows ?? []), ...list] : list;
			full = !!more && list.length >= size;
			error = '';
		} catch (e) {
			if (mine === run) error = (e as Error).message;
		}
		if (mine === run) loading = false;
	}
	/** Reads the list again. */
	export const reload = () => fetchPage();

	$effect(() => {
		path;
		JSON.stringify(query);
		untrack(() => fetchPage());
	});
</script>

<div class="card" aria-busy={loading}>
	{#if error}<div class="p-3"><Alert text={error} /></div>{/if}
	<div class="overflow-x-auto">
		<table class="w-full border-collapse text-left">
			<thead>
				<tr class="border-b border-line text-xs text-muted">
					{#each columns as c (c.key)}<th class="px-4 py-2 font-medium whitespace-nowrap {c.wide ? 'max-lg:hidden' : ''}">{c.label}</th>{/each}
					{#if actions}<th class="px-4 py-2"><span class="sr-only">Actions</span></th>{/if}
				</tr>
			</thead>
			<tbody>
				{#each rows ?? [] as r, i (r.id ?? r.name ?? i)}
					<tr class="border-b border-line last:border-0 hover:bg-sunken/60">
						{#each columns as c (c.key)}
							{const v = $derived(c.text ? c.text(r) : r[c.key])}
							<td class="px-4 py-2.5 align-middle {c.wide ? 'max-lg:hidden' : ''} {c.kind === 'time' || c.kind === 'day' ? 'whitespace-nowrap' : ''}">
								{#if v === null || v === undefined || v === ''}<span class="text-muted">–</span>
								{:else if c.kind === 'time'}{time(v)}
								{:else if c.kind === 'day'}{day(v)}
								{:else if c.kind === 'badge'}<Badge value={v} />
								{:else if c.kind === 'words'}{words(v)}
								{:else if c.kind === 'mono'}<span class="font-mono text-xs break-all">{v}</span>
								{:else}<span class="line-clamp-2 max-w-md break-words">{v}</span>{/if}
							</td>
						{/each}
						{#if actions}<td class="px-4 py-1.5"><div class="flex justify-end gap-1.5">{@render actions(r)}</div></td>{/if}
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
	{#if rows === null && !error}<p class="p-8 text-center text-muted">Loading…</p>
	{:else if rows?.length === 0}<p class="p-8 text-center text-muted">{empty}</p>{/if}
	{#if full}<div class="border-t border-line p-2 text-center"><button type="button" class="button small" disabled={loading} onclick={() => fetchPage(rows?.at(-1))}>Show more</button></div>{/if}
</div>
