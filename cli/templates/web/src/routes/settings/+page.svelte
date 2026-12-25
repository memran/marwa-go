<script lang="ts">
	import { put, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Head from '#lib/components/Head.svelte';
	import { load, session } from '#lib/session.svelte.ts';
	import { toast } from '#lib/ui.svelte.ts';
	let value = $state<Row>({ name: session.me?.tenant });
	async function rename(v: Row) {
		await put('/tenant', v);
		await load();
		toast('Saved');
	}
</script>

<Head title="Settings" about="Of the organization. Your own are in your account." />
<section class="card max-w-xl p-5"><Form fields={[{ name: 'name', label: 'Name of the organization', required: true }]} bind:value submit={rename} /></section>
