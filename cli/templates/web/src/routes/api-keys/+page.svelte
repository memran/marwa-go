<script lang="ts">
	import { del, get, post, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Head from '#lib/components/Head.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import Secret from '#lib/components/Secret.svelte';
	import Table from '#lib/components/Table.svelte';
	import { can, session } from '#lib/session.svelte.ts';
	import { ask, attempt } from '#lib/ui.svelte.ts';
	let table = $state<Table>();
	let permissions = $state<Row[]>([]);
	let adding = $state(false);
	let secret = $state('');
	let value = $state<Row>({});
	get('/permissions').then((p) => (permissions = p), () => (permissions = session.me!.permissions.map((name: string) => ({ name, about: name })))); // without the right to see them, names have to do
	const options = $derived(permissions.filter((p) => can(p.name)).map((p) => [p.name, p.about] as [string, string]));

	function begin() {
		value = { name: '', permissions: [], expires: '' };
		adding = true;
	}
	async function add(v: Row) {
		// A key works to the end of its last day.
		const made = await post('/api-keys', { name: v.name, permissions: v.permissions, expires_at: v.expires ? new Date(v.expires + 'T23:59:59').toISOString() : null });
		adding = false;
		secret = made.secret;
		table?.reload();
	}
	async function revoke(r: Row) {
		if ((await ask('Revoke ' + r.name + '?', 'Software that uses this key loses access at once.', 'Revoke')) && (await attempt('Revoked ' + r.name, () => del('/api-keys/' + r.id)))) table?.reload();
	}
</script>

<Head title="API keys" about="For software that works with your data. The API is described at /openapi.json.">
	<button type="button" class="button primary" onclick={begin}><Icon name="plus" size={16} />New key</button>
</Head>
<Table bind:this={table} path="/api-keys" empty="There are no API keys." columns={[
	{ key: 'name', label: 'Name' }, { key: 'hint', label: 'Starts with', kind: 'mono' }, { key: 'permissions', label: 'May', text: (r) => r.permissions.join(', '), wide: true },
	{ key: 'created_by', label: 'Created by', wide: true }, { key: 'last_used_at', label: 'Last used', kind: 'time' }, { key: 'expires_at', label: 'Expires', kind: 'day' }
]}>
	{#snippet actions(r)}<button type="button" class="button small" onclick={() => revoke(r)}>Revoke</button>{/snippet}
</Table>

{#if adding}
	<Modal title="New API key" onclose={() => (adding = false)}>
		<Form bind:value submit={add} action="Create" oncancel={() => (adding = false)} fields={[
			{ name: 'name', label: 'Name', required: true, placeholder: 'Website' }, { name: 'permissions', label: 'It may', type: 'checks', options }, { name: 'expires', label: 'Last day', type: 'date', hint: 'Empty: it does not expire' }
		]} />
	</Modal>
{/if}
{#if secret}<Secret title="Your new API key" about="Send it with every request, as: Authorization: Bearer KEY." {secret} onclose={() => (secret = '')} />{/if}
