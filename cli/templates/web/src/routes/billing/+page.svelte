<script lang="ts">
	import { get, post, type Row } from '#lib/api.ts';
	import Alert from '#lib/components/Alert.svelte';
	import Badge from '#lib/components/Badge.svelte';
	import Head from '#lib/components/Head.svelte';
	import Meter from '#lib/components/Meter.svelte';
	import { count, day, price, words } from '#lib/format.ts';
	import { can } from '#lib/session.svelte.ts';
	import { ask, attempt } from '#lib/ui.svelte.ts';
	let now = $state<Row | null>(null);
	let plans = $state<Row[]>([]);
	let error = $state('');
	const read = () => Promise.all([get('/billing'), get('/plans')]).then(([b, p]) => ((now = b), (plans = p)), (e) => (error = e.message));
	read();
	const paid = $derived(now?.status === 'active' || now?.status === 'past_due');
	const plan = $derived(plans.find((p) => p.id === now?.plan));

	const choose = (p: Row) => attempt('Opening the payment page', async () => location.assign((await post('/billing/checkout', { plan: p.id })).url));
	async function cancel() {
		const until = now?.period_end ? 'You keep the plan until ' + day(now.period_end) + '.' : 'The plan ends at once.';
		if ((await ask('Cancel the subscription?', until, 'Cancel the subscription')) && (await attempt('The subscription is canceled', () => post('/billing/cancel')))) read();
	}
</script>

<Head title="Plan and usage" />
<Alert text={error} />
{#if now}
	<section class="card mb-6 max-w-2xl space-y-4 p-5">
		<div class="flex flex-wrap items-center gap-2">
			<h2 class="text-base font-semibold">{plan?.name ?? now.plan}</h2>
			{#if now.status !== 'none'}<Badge value={now.status} />{/if}
			{#if paid && !now.cancel_at_end && can('billing.write')}<button type="button" class="button small ml-auto" onclick={cancel}>Cancel the subscription</button>{/if}
		</div>
		{#if now.status === 'trial'}<p>Your trial ends on {day(now.period_end)}. After that, you have the plan {plans[0]?.name}.</p>
		{:else if now.status === 'past_due'}<p class="text-warning-ink">The last payment is missing. Please pay soon to keep the plan.</p>
		{:else if now.cancel_at_end}<p>Canceled; it ends on {day(now.period_end)}.</p>
		{:else if paid && now.period_end}<p class="text-muted">Paid until {day(now.period_end)}.</p>{/if}
		{#each Object.entries(now.limits as Record<string, number>).sort() as [name, limit] (name)}<Meter label={words(name)} used={now.used[name] ?? 0} {limit} />{/each}
	</section>

	<h2 class="mb-3 text-base font-semibold">Plans</h2>
	<div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
		{#each plans as p (p.id)}
			{const mine = $derived(p.id === now.plan)}
			<section class="card flex flex-col p-5 {mine ? 'border-accent' : ''}">
				<div class="flex items-center gap-2"><h3 class="font-semibold">{p.name}</h3>{#if mine}<Badge value="Your plan" as="accent" />{/if}</div>
				<p class="mt-1 mb-3"><span class="text-2xl font-semibold tracking-tight">{p.price ? price(p.price, p.currency) : 'Free'}</span>{#if p.price}<span class="ml-1 text-muted">a month</span>{/if}</p>
				<ul class="mb-4 flex-1 space-y-1">
					{#each Object.entries((p.limits ?? {}) as Record<string, number>).sort() as [name, limit] (name)}<li>{limit < 0 ? 'Unlimited' : count(limit)} {words(name).toLowerCase()}{name === 'seats' ? '' : ' a month'}</li>{/each}
					{#each p.features as f (f)}<li>{words(f)}</li>{/each}
				</ul>
				{#if now.payments && p.price && can('billing.write') && !(mine && paid)}<button type="button" class="button primary" onclick={() => choose(p)}>{mine ? 'Subscribe' : 'Choose ' + p.name}</button>{/if}
			</section>
		{/each}
	</div>
	{#if !now.payments}<p class="mt-4 text-muted">To change your plan, please contact us.</p>{/if}
{/if}
