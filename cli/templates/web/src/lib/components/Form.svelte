<script lang="ts" module>
	export type Field = {
		name: string;
		label: string;
		type?: 'text' | 'password' | 'email' | 'url' | 'date' | 'select' | 'area' | 'lines' | 'checks';
		options?: [string, string][]; // value and text, for select and checks
		hint?: string;
		required?: boolean;
		min?: number; // length
		placeholder?: string;
		autocomplete?: AutoFill;
	};
	type AutoFill = import('svelte/elements').FullAutoFill;
</script>

<script lang="ts">
	import type { Snippet } from 'svelte';
	import { ApiError, type Row } from '#lib/api.ts';
	import { words } from '#lib/format.ts';
	import Alert from './Alert.svelte';
	let {
		fields,
		value = $bindable(),
		submit,
		action = 'Save',
		wide = false,
		oncancel,
		children
	}: { fields: Field[]; value: Row; submit: (v: Row) => Promise<unknown>; action?: string; wide?: boolean; oncancel?: () => void; children?: Snippet } = $props();

	let error = $state('');
	let problems = $state<Record<string, string>>({}); // of the fields
	let busy = $state(false);
	const uid = $props.id();

	async function send(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		problems = {};
		try {
			await submit($state.snapshot(value));
		} catch (x) {
			problems = x instanceof ApiError ? x.fields : {};
			const unknown = Object.entries(problems).filter(([k]) => !fields.some((f) => f.name === k));
			if (unknown.length) error = unknown.map(([k, v]) => words(k) + ' ' + v + '.').join(' ');
			else if (!Object.keys(problems).length) error = (x as Error).message;
		}
		busy = false;
	}
	function tick(name: string, v: string, on: boolean) {
		const rest = (value[name] ?? []).filter((x: string) => x !== v);
		value[name] = on ? [...rest, v] : rest;
	}
</script>

<form onsubmit={send} class="space-y-4">
	{#each fields as f (f.name)}
		{const id = $derived(uid + f.name)}
		{const about = $derived(problems[f.name] || f.hint ? id + '-about' : undefined)}
		<div>
			{#if f.type === 'checks'}
				<fieldset aria-describedby={about}>
					<legend class="mb-1 font-medium">{f.label}</legend>
					<div class="grid gap-1.5 sm:grid-cols-2">
						{#each f.options ?? [] as [v, text] (v)}
							<label class="flex items-start gap-2"
								><input type="checkbox" class="mt-0.5 size-4 accent-accent" checked={(value[f.name] ?? []).includes(v)} onchange={(e) => tick(f.name, v, e.currentTarget.checked)} /><span>{text}</span></label
							>
						{/each}
					</div>
				</fieldset>
			{:else}
				<label class="mb-1 block font-medium" for={id}>{f.label}</label>
				{#if f.type === 'select'}
					<select {id} class="input" bind:value={value[f.name]} required={f.required} aria-describedby={about}>
						{#each f.options ?? [] as [v, text] (v)}<option value={v}>{text}</option>{/each}
					</select>
				{:else if f.type === 'area'}
					<textarea {id} class="input" rows="4" bind:value={value[f.name]} required={f.required} placeholder={f.placeholder} aria-describedby={about}></textarea>
				{:else if f.type === 'lines'}
					<textarea {id} class="input font-mono text-xs" rows="3" required={f.required} placeholder={f.placeholder} aria-describedby={about} value={(value[f.name] ?? []).join('\n')}
						onchange={(e) => (value[f.name] = e.currentTarget.value.split(/[\s,;]+/).filter(Boolean))}></textarea>
				{:else}
					<input {id} class="input" type={f.type ?? 'text'} minlength={f.min} autocomplete={f.autocomplete ?? 'off'} required={f.required} placeholder={f.placeholder} aria-describedby={about} aria-invalid={!!problems[f.name]} bind:value={value[f.name]} />
				{/if}
			{/if}
			{#if problems[f.name]}<p id={about} role="alert" class="mt-1 text-xs text-critical-ink">{f.label} {problems[f.name]}.</p>
			{:else if f.hint}<p id={about} class="mt-1 text-xs text-muted">{f.hint}</p>{/if}
		</div>
	{/each}
	{@render children?.()}
	<Alert text={error} />
	<div class="flex justify-end gap-2">
		{#if oncancel}<button type="button" class="button" onclick={oncancel}>Cancel</button>{/if}
		<button class="button primary {wide ? 'w-full' : ''}" disabled={busy}>{busy ? 'Working…' : action}</button>
	</div>
</form>
