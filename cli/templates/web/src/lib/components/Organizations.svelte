<script lang="ts">
	// Shows the organization, changes to another one and creates new ones.
	import { goto } from '$app/navigation';
	import { post, type Row } from '#lib/api.ts';
	import { session, switchTo } from '#lib/session.svelte.ts';
	import { attempt, toast } from '#lib/ui.svelte.ts';
	import Form from './Form.svelte';
	import Modal from './Modal.svelte';
	let adding = $state(false);
	let value = $state<Row>({ name: '' });

	async function choose(e: Event & { currentTarget: HTMLSelectElement }) {
		const box = e.currentTarget, id = box.value;
		if (id === 'new') {
			box.value = session.me?.tenant_id ?? '';
			value = { name: '' };
			adding = true;
		} else if (await attempt('Changed to ' + box.selectedOptions[0].text, () => switchTo(id))) goto('/');
		else box.value = session.me?.tenant_id ?? '';
	}
	async function add(v: Row) {
		const made = await post('/tenants', v);
		await switchTo(made.id);
		adding = false;
		toast('Created ' + made.name);
		goto('/');
	}
</script>

<select class="input w-auto max-w-40 min-w-0 truncate font-medium sm:max-w-72" aria-label="Organization" value={session.me?.tenant_id ?? ''} onchange={choose}>
	{#if !session.me?.tenant_id}<option value="" disabled>No organization</option>{/if}
	{#each session.tenants as t (t.id)}<option value={t.id} disabled={t.status !== 'active'}>{t.name}{t.status !== 'active' ? ' (suspended)' : ''}</option>{/each}
	<option value="new">New organization…</option>
</select>

{#if adding}
	<Modal title="New organization" onclose={() => (adding = false)}>
		<Form fields={[{ name: 'name', label: 'Name', required: true }]} bind:value submit={add} action="Create" oncancel={() => (adding = false)} />
	</Modal>
{/if}
