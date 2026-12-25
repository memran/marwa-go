<script lang="ts">
	import type { Row } from '#lib/api.ts';
	import Head from '#lib/components/Head.svelte';
	import Table from '#lib/components/Table.svelte';
	const details = (r: Row) => Object.entries(r.details ?? {}).map(([k, v]) => k + ': ' + (typeof v === 'object' ? JSON.stringify(v) : v)).join(', ');
</script>

<Head title="Audit log" about="Who changed what, and when." />
<Table path="/audit-log" more="before" columns={[
	{ key: 'at', label: 'Time', kind: 'time' }, { key: 'actor', label: 'Who' }, { key: 'action', label: 'What', kind: 'words' }, { key: 'object', label: 'Object' }, { key: 'details', label: 'Details', text: details, wide: true }, { key: 'ip', label: 'Address', kind: 'mono', wide: true }
]} />
