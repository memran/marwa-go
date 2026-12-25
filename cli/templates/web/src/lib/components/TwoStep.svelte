<script lang="ts">
	import { renderSVG } from 'uqr';
	import { post, type Row } from '#lib/api.ts';
	import Form, { type Field } from '#lib/components/Form.svelte';
	import { load, session } from '#lib/session.svelte.ts';
	import { toast } from '#lib/ui.svelte.ts';
	let doing = $state<'start' | 'scan' | 'stop' | null>(null);
	let value = $state<Row>({});
	let app = $state<{ secret: string; link: string } | null>(null);
	let codes = $state<string[]>([]);
	const on = $derived(!!session.me?.two_step);
	const password: Field = { name: 'password', label: 'Current password', type: 'password', required: true, autocomplete: 'current-password' };
	const code: Field = { name: 'code', label: 'Code', required: true, autocomplete: 'one-time-code', hint: 'From your authenticator app, or a recovery code' };
	function begin(what: typeof doing) {
		value = { password: '', code: '' };
		codes = [];
		doing = what;
	}
	async function start(v: Row) {
		app = await post('/auth/two-step/start', { password: v.password });
		begin('scan');
	}
	async function confirm(v: Row) {
		const answer = await post('/auth/two-step/confirm', { code: v.code });
		begin(null);
		app = null;
		codes = answer.recovery_codes;
		await load();
	}
	async function stop(v: Row) {
		await post('/auth/two-step/stop', { password: v.password, code: v.code });
		begin(null);
		toast('Two-step login is off');
		await load();
	}
	const copy = () => navigator.clipboard.writeText(codes.join('\n')).then(() => toast('Copied'), () => toast('Select the codes and copy them yourself.', true));
</script>

<div class="card p-5">
	<h2 class="font-semibold">Two-step login</h2>
	{#if codes.length}
		<p class="mt-1 mb-3"><strong>Keep these recovery codes somewhere safe, not on your phone.</strong> Each one lets you sign in once if you lose the phone. They are shown only now.</p>
		<ul class="mb-3 grid grid-cols-1 gap-1 rounded-md border border-line p-3 font-mono sm:grid-cols-2">{#each codes as c (c)}<li>{c}</li>{/each}</ul>
		<div class="flex justify-end gap-2">
			<button class="button" onclick={copy}>Copy</button>
			<button class="button primary" onclick={() => (codes = [])}>I have saved them</button>
		</div>
	{:else if doing === 'start'}
		<p class="mt-1 mb-3 text-muted">Enter your password to begin.</p>
		<Form bind:value submit={start} action="Continue" oncancel={() => begin(null)} fields={[password]} />
	{:else if doing === 'scan' && app}
		<ol class="mt-1 mb-3 list-decimal space-y-1 pl-5">
			<li>Open an authenticator app on your phone, such as Google Authenticator or Microsoft Authenticator.</li>
			<li>Add an account and scan this picture.</li>
			<li>Enter the 6 digits that the app shows.</li>
		</ol>
		<div class="mb-3 w-48 rounded-md bg-white p-2" role="img" aria-label="QR code for the authenticator app">{@html renderSVG(app.link, { border: 1 })}</div>
		<p class="mb-3 text-xs text-muted">If you cannot scan it, enter this key: <span class="font-mono break-all select-all">{app.secret.match(/.{1,4}/g)?.join(' ')}</span></p>
		<Form bind:value submit={confirm} action="Turn on" oncancel={() => begin(null)} fields={[{ ...code, hint: '' }]} />
	{:else if doing === 'stop'}
		<p class="mt-1 mb-3 text-muted">Your password alone will be enough to sign in. To move to another phone, turn it off and on again.</p>
		<Form bind:value submit={stop} action="Turn off" oncancel={() => begin(null)} fields={[password, code]} />
	{:else if on}
		<p class="mt-1 mb-3 text-good-ink">On. Signing in needs your password and a code from your phone.</p>
		<div class="flex justify-end gap-2">
			<button class="button danger" onclick={() => begin('stop')}>Turn off</button>
		</div>
	{:else}
		<p class="mt-1 mb-3 text-muted">Off. With it, somebody who learns your password still cannot sign in without your phone.</p>
		<div class="flex justify-end"><button class="button primary" onclick={() => begin('start')}>Turn on</button></div>
	{/if}
</div>
