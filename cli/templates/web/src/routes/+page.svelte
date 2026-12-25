<script lang="ts">
	import { get, type Row } from '#lib/api.ts';
	import Alert from '#lib/components/Alert.svelte';
	import Badge from '#lib/components/Badge.svelte';
	import Head from '#lib/components/Head.svelte';
	import Meter from '#lib/components/Meter.svelte';
	import { day, time, words } from '#lib/format.ts';
	import { can, session } from '#lib/session.svelte.ts';

	let billing = $state<Row | null>(null);
	let plans = $state<Row[]>([]);
	let changes = $state<Row[] | null>(null);
	let error = $state('');
	const fail = (e: Error) => (error = e.message);
	if (can('billing.read')) {
		get('/billing').then((b) => (billing = b), fail);
		get('/plans').then((p) => (plans = p), fail);
	}
	if (can('audit.read')) get('/audit-log', { limit: 8 }).then((l) => (changes = l), fail);

	const next = $derived(
		[
			{ to: '/members', title: 'Invite your team', text: 'Add colleagues and choose what they may do.', show: can('members.write') },
			{ to: '/account', title: 'Turn on two-step login', text: 'Protect your account with a code from your phone.', show: !session.me?.two_step },
			{ to: '/api-keys', title: 'Connect your software', text: 'Create a key for the API.', show: can('keys.write') }
		].filter((n) => n.show)
	);
</script>

<Head title="Hello, {session.me?.name}" about={session.me?.tenant ? 'You are ' + session.me.role + ' of ' + session.me.tenant + '.' : ''} />
<Alert text={error} />

{#if !session.me?.tenant_id}
	<div class="card max-w-xl p-5">
		<h2 class="font-semibold">You do not work in an organization</h2>
		<p class="mt-1 text-muted">Choose or create one at the top of the page, or open the link of an invitation.{#if session.me?.staff} To manage all organizations, go to <a class="link" href="/admin">All organizations</a>.{/if}</p>
	</div>
{/if}

<div class="grid items-start gap-4 lg:grid-cols-2">
	{#if billing}
		<section class="card space-y-4 p-5">
			<div class="flex items-center gap-2"><h2 class="font-semibold">Plan: {plans.find((p) => p.id === billing!.plan)?.name ?? billing.plan}</h2>{#if billing.status !== 'none'}<Badge value={billing.status} />{/if}<a class="link ml-auto" href="/billing">Details</a></div>
			{#if billing.status === 'trial'}<p class="text-muted">Your trial ends on {day(billing.period_end)}.</p>{/if}
			{#each Object.entries(billing.limits as Record<string, number>).sort() as [name, limit] (name)}<Meter label={words(name)} used={billing.used[name] ?? 0} {limit} />{/each}
		</section>
	{/if}
	{#if next.length}
		<section class="card p-5">
			<h2 class="mb-1 font-semibold">What to do next</h2>
			<ul class="divide-y divide-line">
				{#each next as n (n.to)}<li class="py-2.5 last:pb-0"><a class="link font-medium" href={n.to}>{n.title}</a><p class="text-muted">{n.text}</p></li>{/each}
			</ul>
		</section>
	{/if}
	{#if changes}
		<section class="card p-5 lg:col-span-2">
			<div class="mb-1 flex"><h2 class="font-semibold">Latest changes</h2><a class="link ml-auto" href="/audit-log">All</a></div>
			<ul class="divide-y divide-line">
				{#each changes as c (c.id)}
					<li class="flex flex-wrap gap-x-3 py-2"><span class="font-medium">{words(c.action)}</span><span class="min-w-0 flex-1 truncate text-muted">{c.actor}</span><span class="text-muted">{time(c.at)}</span></li>
				{:else}<li class="py-2 text-muted">Nothing has changed yet.</li>{/each}
			</ul>
		</section>
	{/if}
</div>
