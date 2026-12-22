<script lang="ts">
	import { Button } from '@pocket-id/ui/button';
	import { api, act } from '$lib/api';
	import { isAdmin, session, loadBackground } from '$lib/session.svelte';
	import Confirm from './Confirm.svelte';
	import IconUpload from '~icons/solar/upload-minimalistic-linear';

	let input = $state<HTMLInputElement>();
	let removing = $state(false);

	async function upload(e: Event) {
		const file = (e.target as HTMLInputElement).files?.[0];
		if (!file) return;
		if (await act(() => api('PUT', '/ui/background', undefined, { raw: file }), 'Background updated')) {
			await loadBackground();
		}
		(e.target as HTMLInputElement).value = '';
	}
</script>

<div>
	<h2 class="mb-2 text-heading font-semibold">Appearance</h2>
	<div class="aspect-video w-full overflow-hidden rounded-lg border border-border bg-fill-muted">
		{#if session.background}<img src={session.background} alt="Background" class="h-full w-full object-cover" />
		{:else}<div class="flex h-full items-center justify-center text-caption text-fg-subtle">No background image</div>{/if}
	</div>
	{#if isAdmin()}
		<div class="mt-2 flex gap-2">
			<input bind:this={input} type="file" accept="image/jpeg,image/png,image/webp" class="hidden" onchange={upload} />
			<Button size="sm" variant="secondary" onclick={() => input?.click()}><IconUpload /> Upload image</Button>
			{#if session.background}<Button size="sm" variant="ghost" class="text-danger-fg" onclick={() => (removing = true)}>Remove</Button>{/if}
		</div>
	{/if}
	<p class="mt-2 text-caption text-fg-muted">Shown beside the sign-in card and, faintly, behind the app. JPEG, PNG or WebP up to 10 MB.</p>
</div>

<Confirm bind:open={removing} title="Remove the background image?" action="Remove" destructive
	onconfirm={() => act(() => api('DELETE', '/ui/background').then(loadBackground), 'Background removed')} />
