<script lang="ts">
	import { tone, words, type Tone } from '#lib/format.ts';
	import Icon, { type IconName } from './Icon.svelte';
	let { value, as }: { value: unknown; as?: Tone } = $props();
	const looks: Record<Tone, [IconName, string]> = {
		good: ['check', 'text-good-ink bg-good/10'],
		warning: ['alert', 'text-warning-ink bg-warning/15'],
		critical: ['cross', 'text-critical-ink bg-critical/10'],
		accent: ['pulse', 'text-accent bg-accent-soft'],
		neutral: ['dot', 'text-muted bg-sunken']
	};
	const look = $derived(looks[as ?? tone(value)]);
</script>

<span class="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap {look[1]}"><Icon name={look[0]} size={12} />{words(value)}</span>
