<script lang="ts">
	import { del, post, put, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Head from '#lib/components/Head.svelte';
	import Table from '#lib/components/Table.svelte';
	import TwoStep from '#lib/components/TwoStep.svelte';
	import { browser } from '#lib/format.ts';
	import { load, session } from '#lib/session.svelte.ts';
	import { attempt, toast } from '#lib/ui.svelte.ts';
	let table = $state<Table>();
	let name = $state<Row>({ name: session.me?.name });
	let password = $state<Row>({ password: '', new: '' });
	async function rename(v: Row) {
		await put('/auth/me', v);
		await load();
		toast('Saved');
	}
	async function change(v: Row) {
		await post('/auth/password', v);
		password = { password: '', new: '' };
		toast('Your password is changed; other devices are signed out');
		table?.reload();
	}
</script>

<Head title="Your account" about={session.me?.email} />
<div class="grid items-start gap-4 lg:grid-cols-2">
	<div class="space-y-4">
	<section class="card p-5"><h2 class="mb-3 font-semibold">Name</h2><Form fields={[{ name: 'name', label: 'Your name', required: true, autocomplete: 'name' }]} bind:value={name} submit={rename} /></section>
	<section class="card p-5">
		<h2 class="mb-3 font-semibold">Password</h2>
		<Form bind:value={password} submit={change} action="Change password" fields={[
			{ name: 'password', label: 'Current password', type: 'password', required: true, autocomplete: 'current-password' }, { name: 'new', label: 'New password', type: 'password', required: true, min: 12, autocomplete: 'new-password', hint: 'At least 12 characters' }
		]} />
	</section>
	</div>
	<TwoStep />
</div>
<h2 class="mt-6 mb-3 text-base font-semibold">Where you are signed in</h2>
<Table bind:this={table} path="/auth/sessions" columns={[{ key: 'user_agent', label: 'Device', text: (r) => browser(r.user_agent) }, { key: 'ip', label: 'Address', kind: 'mono' }, { key: 'seen_at', label: 'Last seen', kind: 'time' }, { key: 'created_at', label: 'Signed in', kind: 'time', wide: true }]}>
	{#snippet actions(r)}
		{#if r.current}<span class="text-xs text-muted">This device</span>
		{:else}<button type="button" class="button small" onclick={() => attempt('Signed out there', () => del('/auth/sessions/' + r.id)).then(() => table?.reload())}>Sign out</button>{/if}
	{/snippet}
</Table>
