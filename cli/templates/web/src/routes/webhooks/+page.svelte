<script lang="ts">
	import { del, post, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Head from '#lib/components/Head.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import Secret from '#lib/components/Secret.svelte';
	import Table from '#lib/components/Table.svelte';
	import { ask, attempt } from '#lib/ui.svelte.ts';
	let table = $state<Table>();
	let adding = $state(false);
	let shown = $state<Row | null>(null); // whose deliveries are open
	let secret = $state('');
	let value = $state<Row>({});

	function begin() {
		value = { url: 'https://', events: [] };
		adding = true;
	}
	async function add(v: Row) {
		const made = await post('/webhooks', v);
		adding = false;
		secret = made.secret;
		table?.reload();
	}
	async function remove(r: Row) {
		if ((await ask('Delete the webhook?', r.url + ' gets no more events.', 'Delete')) && (await attempt('Deleted the webhook', () => del('/webhooks/' + r.id)))) table?.reload();
	}
</script>

<Head title="Webhooks" about="We call your addresses when something happens, and repeat it until they answer.">
	<button type="button" class="button primary" onclick={begin}><Icon name="plus" size={16} />New webhook</button>
</Head>
<Table bind:this={table} path="/webhooks" empty="There are no webhooks." columns={[
	{ key: 'url', label: 'Address', kind: 'mono' }, { key: 'events', label: 'Events', text: (r) => r.events.join(', ') || 'All' }, { key: 'disabled', label: 'Status', kind: 'badge', text: (r) => (r.disabled ? 'disabled' : 'active') }, { key: 'created_at', label: 'Created', kind: 'day', wide: true }
]}>
	{#snippet actions(r)}
		<button type="button" class="button small" onclick={() => (shown = r)}>Deliveries</button>
		<button type="button" class="button small" onclick={() => remove(r)}>Delete</button>
	{/snippet}
</Table>

{#if adding}
	<Modal title="New webhook" onclose={() => (adding = false)}>
		<Form bind:value submit={add} action="Create" oncancel={() => (adding = false)} fields={[
			{ name: 'url', label: 'Address', type: 'url', required: true }, { name: 'events', label: 'Events', type: 'lines', placeholder: 'member.joined\nmember.removed', hint: 'One in each line; empty: all' }
		]} />
	</Modal>
{/if}
{#if shown}
	<Modal title="Latest deliveries" wide onclose={() => (shown = null)}>
		<p class="mb-3 font-mono text-xs break-all text-muted">{shown.url}</p>
		<Table path="/webhooks/{shown.id}/deliveries" empty="Nothing was sent yet." columns={[
			{ key: 'created_at', label: 'Time', kind: 'time' }, { key: 'event', label: 'Event' }, { key: 'delivered_at', label: 'Status', kind: 'badge', text: (r) => (r.delivered_at ? 'delivered' : 'waiting') }, { key: 'attempts', label: 'Attempts' }, { key: 'result', label: 'Answer' }
		]} />
	</Modal>
{/if}
{#if secret}<Secret title="Your new webhook" about="Check the signature of every call with this secret." {secret} onclose={() => (secret = '')} />{/if}
