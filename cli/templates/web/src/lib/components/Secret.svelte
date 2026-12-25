<script lang="ts">
	// Something that the server shows only once.
	import { toast } from '#lib/ui.svelte.ts';
	import Icon from './Icon.svelte';
	import Modal from './Modal.svelte';
	let { title, about, secret, onclose }: { title: string; about: string; secret: string; onclose: () => void } = $props();
	const copy = () => navigator.clipboard.writeText(secret).then(() => toast('Copied'), () => toast('Select the text and copy it yourself.', true));
</script>

<Modal {title} {onclose}>
	<p class="mb-3">{about} <strong>It is shown only now.</strong></p>
	<div class="flex items-center gap-2 rounded-md border border-line bg-sunken p-3">
		<code class="flex-1 text-xs break-all select-all">{secret}</code>
		<button type="button" class="button small" onclick={copy}><Icon name="copy" size={14} />Copy</button>
	</div>
	<div class="mt-5 flex justify-end"><button type="button" class="button primary" onclick={onclose}>I have saved it</button></div>
</Modal>
