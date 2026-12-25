<script lang="ts">
	import { del, get, post, put, type Row } from '#lib/api.ts';
	import Form from '#lib/components/Form.svelte';
	import Head from '#lib/components/Head.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import Table from '#lib/components/Table.svelte';
	import Tabs from '#lib/components/Tabs.svelte';
	import { words } from '#lib/format.ts';
	import { can, load, session } from '#lib/session.svelte.ts';
	import { ask, attempt, toast } from '#lib/ui.svelte.ts';

	let tab = $state('members');
	let table = $state<Table>();
	let roles = $state<Row[]>([]);
	let permissions = $state<Row[]>([]);
	let doing = $state<{ what: 'invite' | 'member' | 'role'; row?: Row } | null>(null);
	let value = $state<Row>({});
	const write = can('members.write');
	const fail = (e: Error) => toast(e.message, true);
	const readRoles = () => get('/roles').then((r) => (roles = r), fail);
	readRoles();
	get('/permissions').then((p) => (permissions = p), fail);

	// Nobody can give more rights than they have.
	const givable = $derived(roles.filter((r) => (r.name !== 'owner' || session.me?.role === 'owner') && r.permissions.every(can)).map((r) => [r.name, words(r.name)] as [string, string]));

	function begin(what: 'invite' | 'member' | 'role', row?: Row) {
		value = what === 'invite' ? { email: '', role: 'member' } : what === 'member' ? { role: row!.role } : { name: row?.name ?? '', permissions: [...(row?.permissions ?? [])] };
		doing = { what, row };
	}
	const end = () => (doing = null);
	async function save(v: Row) {
		const { what, row } = doing!;
		if (what === 'invite') {
			await post('/invitations', v);
			toast('Invited ' + v.email);
		} else if (what === 'member') {
			await put('/members/' + row!.id, v);
			toast('Changed the role of ' + row!.name);
			if (row!.id === session.me?.user_id) await load();
		} else {
			await put('/roles/' + encodeURIComponent(v.name), { permissions: v.permissions });
			toast('Saved the role ' + v.name);
			readRoles();
		}
		end();
		table?.reload();
	}
	async function remove(path: string, title: string, text: string, action: string, done: string) {
		if ((await ask(title, text, action)) && (await attempt(done, () => del(path)))) {
			readRoles();
			table?.reload();
		}
	}
	async function leave(r: Row) {
		if (r.id !== session.me?.user_id) return remove('/members/' + r.id, 'Remove ' + r.name + '?', r.email + ' loses access to ' + session.me?.tenant + ' at once.', 'Remove', 'Removed ' + r.name);
		if ((await ask('Leave ' + session.me?.tenant + '?', 'You lose access at once. To return, you need an invitation.', 'Leave')) && (await attempt('You have left', () => del('/members/' + r.id)))) await load();
	}
</script>

<Head title="Members" about="Who works in {session.me?.tenant}, and what they may do.">
	{#if write && tab === 'roles'}<button type="button" class="button primary" onclick={() => begin('role')}><Icon name="plus" size={16} />New role</button>
	{:else if write}<button type="button" class="button primary" onclick={() => begin('invite')}><Icon name="plus" size={16} />Invite somebody</button>{/if}
</Head>
<Tabs tabs={[['members', 'Members'], ['invitations', 'Open invitations'], ['roles', 'Roles']]} bind:value={tab} />

{#if tab === 'members'}
	<Table bind:this={table} path="/members" columns={[
		{ key: 'name', label: 'Name' }, { key: 'email', label: 'Email' }, { key: 'role', label: 'Role', kind: 'words' },
		{ key: 'two_step', label: 'Two-step login', text: (r) => (r.two_step ? 'On' : 'Off'), wide: true }, { key: 'joined_at', label: 'Joined', kind: 'day', wide: true }
	]} actions={write ? memberActions : undefined} />
{:else if tab === 'invitations'}
	<Table bind:this={table} path="/invitations" empty="There are no open invitations." columns={[
		{ key: 'email', label: 'Email' }, { key: 'role', label: 'Role', kind: 'words' }, { key: 'invited_by', label: 'Invited by', wide: true }, { key: 'expires_at', label: 'Valid until', kind: 'time' }
	]} actions={write ? invitationActions : undefined} />
{:else}
	<Table bind:this={table} path="/roles" columns={[
		{ key: 'name', label: 'Role', kind: 'words' }, { key: 'permissions', label: 'May', text: (r) => r.permissions.map((n: string) => permissions.find((p) => p.name === n)?.about ?? n).join('; ') }
	]} actions={write ? roleActions : undefined} />
{/if}

{#snippet memberActions(r: Row)}
	{#if givable.some(([name]) => name === r.role)}
		<button type="button" class="button small" onclick={() => begin('member', r)}>Change role</button>
		<button type="button" class="button small" onclick={() => leave(r)}>{r.id === session.me?.user_id ? 'Leave' : 'Remove'}</button>
	{/if}
{/snippet}
{#snippet invitationActions(r: Row)}
	<button type="button" class="button small" onclick={() => attempt('Sent again to ' + r.email, () => post('/invitations', { email: r.email, role: r.role })).then(() => table?.reload())}>Send again</button>
	<button type="button" class="button small" onclick={() => remove('/invitations/' + r.id, 'Withdraw the invitation?', 'The link that ' + r.email + ' got stops working.', 'Withdraw', 'Withdrawn')}>Withdraw</button>
{/snippet}
{#snippet roleActions(r: Row)}
	{#if r.built_in}<span class="text-xs text-muted">Built in</span>
	{:else}
		<button type="button" class="button small" onclick={() => begin('role', r)}>Change</button>
		<button type="button" class="button small" onclick={() => remove('/roles/' + encodeURIComponent(r.name), 'Delete the role ' + r.name + '?', 'This works only if nobody has it.', 'Delete', 'Deleted the role')}>Delete</button>
	{/if}
{/snippet}

{#if doing?.what === 'invite'}
	<Modal title="Invite somebody" onclose={end}>
		<Form bind:value submit={save} action="Send the invitation" oncancel={end} fields={[
			{ name: 'email', label: 'Email address', type: 'email', required: true, hint: 'They get a link that works for 7 days' }, { name: 'role', label: 'Role', type: 'select', options: givable, required: true }
		]} />
	</Modal>
{:else if doing?.what === 'member'}
	<Modal title="Role of {doing.row?.name}" onclose={end}>
		<Form bind:value submit={save} oncancel={end} fields={[{ name: 'role', label: 'Role', type: 'select', options: givable, required: true }]} />
	</Modal>
{:else if doing}
	<Modal title={doing.row ? 'Change the role ' + doing.row.name : 'New role'} onclose={end}>
		<Form bind:value submit={save} oncancel={end} fields={[
			...(doing.row ? [] : [{ name: 'name', label: 'Name', required: true, placeholder: 'support', hint: 'Lower case letters, digits and hyphens' }]),
			{ name: 'permissions', label: 'Whoever has it may', type: 'checks', options: permissions.filter((p) => can(p.name)).map((p) => [p.name, p.about]) }
		]} />
	</Modal>
{/if}
