<script lang="ts">
	import '../app.css';
	import type { Snippet } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import Icon from '#lib/components/Icon.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import Organizations from '#lib/components/Organizations.svelte';
	import { menu } from '#lib/menu.ts';
	import { can, load, session, signOut } from '#lib/session.svelte.ts';
	import { name } from '#lib/site.ts';
	import { dismiss, question, setTheme, startTheme, theme, toasts } from '#lib/ui.svelte.ts';

	let { children }: { children: Snippet } = $props();
	let open = $state(false); // the menu, on small screens

	startTheme();
	load();

	// Pages for people who are not signed in; they have no menu.
	const outside = $derived(['/login', '/register', '/verify', '/forgot', '/reset', '/invite'].includes(page.url.pathname));
	const shown = $derived(menu.map(([title, items]) => [title, items.filter((i) => can(i.needs) && (!i.staff || session.me?.staff))] as const).filter(([, items]) => items.length));
	const isHere = (to: string) => page.url.pathname === to || (to !== '/' && page.url.pathname.startsWith(to + '/'));

	$effect(() => {
		if (session.ready && !session.me && !outside) goto('/login?to=' + encodeURIComponent(page.url.pathname + page.url.search), { replaceState: true });
	});
	$effect(() => {
		page.url.pathname;
		open = false;
	});
</script>

{#if outside}
	{@render children()}
{:else if session.me}
	<div class="min-h-dvh lg:pl-60">
		{#if open}<button type="button" class="fixed inset-0 z-30 bg-black/50 lg:hidden" aria-label="Close the menu" onclick={() => (open = false)}></button>{/if}
		<aside class="fixed inset-y-0 left-0 z-40 flex w-60 flex-col bg-side text-side-ink transition-transform lg:translate-x-0 {open ? '' : 'max-lg:invisible max-lg:-translate-x-full'}">
			<a href="/" class="flex h-14 items-center gap-2.5 px-4 font-semibold text-white"><img src="/icon.svg" alt="" width="26" height="26" /><span class="truncate">{name}</span></a>
			<nav class="flex-1 overflow-y-auto px-2 pb-6 [color-scheme:dark] [scrollbar-width:thin]" aria-label="Main">
				{#each shown as [title, items] (title)}
					{#if title}<div class="mt-4 mb-1 px-2.5 text-xs font-medium opacity-60">{title}</div>{/if}
					{#each items as i (i.to)}
						<a href={i.to} aria-current={isHere(i.to) ? 'page' : undefined} class="flex items-center gap-2.5 rounded-md px-2.5 py-1.5 hover:bg-white/8 hover:text-white {isHere(i.to) ? 'bg-white/12 font-medium text-white' : ''}"><Icon name={i.icon} size={16} />{i.text}</a>
					{/each}
				{/each}
			</nav>
		</aside>
		<header class="sticky top-0 z-20 flex h-14 items-center gap-2 border-b border-line bg-surface px-3 sm:px-6">
			<button type="button" class="button lg:hidden" onclick={() => (open = true)} aria-label="Open the menu"><Icon name="menu" /></button>
			<Organizations />
			<div class="ml-auto flex items-center gap-1">
				<button type="button" class="button border-transparent px-2" onclick={() => setTheme(!theme.dark)} aria-label={theme.dark ? 'Use light colours' : 'Use dark colours'}><Icon name={theme.dark ? 'sun' : 'moon'} /></button>
				<a href="/account" class="button max-w-32 border-transparent px-2 sm:max-w-56" title="Your account"><span class="truncate">{session.me.name}</span></a>
				<button type="button" class="button border-transparent px-2" onclick={signOut} aria-label="Sign out" title="Sign out"><Icon name="out" /></button>
			</div>
		</header>
		<!-- Another organization has other data, so its pages start afresh. -->
		<main class="mx-auto max-w-6xl p-4 sm:p-6">{#key session.me.tenant_id}{@render children()}{/key}</main>
	</div>
{:else}
	<p class="p-10 text-center text-muted">Loading…</p>
{/if}

{#if question.now}
	{const q = $derived(question.now)}
	<Modal title={q.title} onclose={() => q.answer(false)}>
		<p class="whitespace-pre-line">{q.text}</p>
		<div class="mt-5 flex justify-end gap-2">
			<button type="button" class="button" onclick={() => q.answer(false)}>Cancel</button>
			<button type="button" class="button {q.danger ? 'danger' : 'primary'}" onclick={() => q.answer(true)}>{q.action}</button>
		</div>
	</Modal>
{/if}
<div class="fixed right-4 bottom-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] flex-col gap-2" aria-live="polite">
	{#each toasts as t (t.id)}
		<div class="card flex items-start gap-2 p-3 shadow-lg">
			<span class={t.bad ? 'text-critical-ink' : 'text-good-ink'}><Icon name={t.bad ? 'cross' : 'check'} /></span><span class="flex-1">{t.text}</span>
			<button type="button" class="text-muted" onclick={() => dismiss(t.id)} aria-label="Dismiss"><Icon name="close" size={14} /></button>
		</div>
	{/each}
</div>
