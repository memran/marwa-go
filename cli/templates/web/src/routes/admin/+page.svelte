<script lang="ts">
	// For those who run the platform.
	import { get, put, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Head from '#lib/components/Head.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import Table from '#lib/components/Table.svelte';
	import { load } from '#lib/session.svelte.ts';
	import { ask, attempt, toast } from '#lib/ui.svelte.ts';
	let table = $state<Table>();
	let search = $state('');
	let typed = $state('');
	let timer: ReturnType<typeof setTimeout>;
	let plans = $state<Row[]>([]);
	let chosen = $state<Row | null>(null); // whose plan is open
	let value = $state<Row>({});
	get('/plans').then((p) => (plans = p), (e) => toast(e.message, true));

	function type(v: string) {
		typed = v;
		clearTimeout(timer);
		timer = setTimeout(() => (search = v.trim()), 250);
	}
	async function setStatus(r: Row) {
		const suspend = r.status === 'active';
		if (suspend && !(await ask('Suspend ' + r.name + '?', 'Its members and API keys lose access until you reactivate it.', 'Suspend'))) return;
		await attempt(suspend ? 'Suspended ' + r.name : 'Reactivated ' + r.name, () => put('/admin/tenants/' + r.id + '/status', { status: suspend ? 'suspended' : 'active' }));
		await load(); // it may be your own
		table?.reload();
	}
	async function open(r: Row) {
		try {
			const s = await get('/admin/tenants/' + r.id + '/subscription');
			const set = s.status !== 'none' && s.status !== 'trial';
			value = { plan: s.plan, status: set ? s.status : 'active', until: set && s.period_end ? s.period_end.slice(0, 10) : '' };
			chosen = { ...r, now: s.status };
		} catch (e) {
			toast((e as Error).message, true);
		}
	}
	async function save(v: Row) {
		await put('/admin/tenants/' + chosen!.id + '/subscription', { plan: v.plan, status: v.status, period_end: v.until ? v.until + 'T23:59:59Z' : null });
		toast('Saved the plan of ' + chosen!.name);
		chosen = null;
	}
</script>

<Head title="All organizations" about="Only the staff of the platform sees this page.">
	<input class="input w-64" type="search" placeholder="Search by name" aria-label="Search by name" value={typed} oninput={(e) => type(e.currentTarget.value)} />
</Head>
<Table bind:this={table} path="/admin/tenants" query={{ search }} more="after" size={100} empty="Nothing matches." columns={[
	{ key: 'name', label: 'Name' }, { key: 'status', label: 'Status', kind: 'badge' }, { key: 'created_at', label: 'Created', kind: 'day' }, { key: 'id', label: 'ID', kind: 'mono', wide: true }
]}>
	{#snippet actions(r)}
		<button type="button" class="button small" onclick={() => open(r)}>Plan</button>
		<button type="button" class="button small" onclick={() => setStatus(r)}>{r.status === 'active' ? 'Suspend' : 'Reactivate'}</button>
	{/snippet}
</Table>

{#if chosen}
	<Modal title="Plan of {chosen.name}" onclose={() => (chosen = null)}>
		{#if chosen.now === 'trial'}<p class="mb-3 text-muted">The trial is still running. Saving replaces it.</p>{:else if chosen.now === 'none'}<p class="mb-3 text-muted">There is no subscription yet.</p>{/if}
		<Form bind:value submit={save} oncancel={() => (chosen = null)} fields={[
			{ name: 'plan', label: 'Plan', type: 'select', required: true, options: plans.map((p) => [p.id, p.name]) },
			{ name: 'status', label: 'Status', type: 'select', required: true, options: [['active', 'Active'], ['past_due', 'Payment missing'], ['canceled', 'Canceled']] },
			{ name: 'until', label: 'Paid until', type: 'date', hint: 'The end of this day in UTC; empty: without an end' }
		]} />
	</Modal>
{/if}
