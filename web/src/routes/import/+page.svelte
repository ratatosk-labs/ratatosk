<script lang="ts">
	import { page } from '$app/state';
	import ImportFolders from '$lib/components/ImportFolders.svelte';
	import ImportFiles from '$lib/components/ImportFiles.svelte';

	// Folders: whole folders in the roots become items. Files: map files to items by hand
	// (a download, a folder, what an item's folder holds but did not match). The tab is in
	// the URL; a path or download opens Files.
	const tab = $derived.by(() => {
		const p = page.url.searchParams;
		return p.get('tab') === 'files' || (!p.get('tab') && (p.get('path') || p.get('downloadId'))) ? 'files' : 'folders';
	});
	const tabs = [
		{ id: 'folders', label: 'Folders' },
		{ id: 'files', label: 'Files' }
	];
</script>

<h1 class="text-display-s font-semibold tracking-tight">Import</h1>
<nav class="mt-4 flex gap-1" aria-label="Import">
	{#each tabs as t (t.id)}
		<a href="?tab={t.id}" data-sveltekit-noscroll data-sveltekit-replacestate
			class="rounded-xs px-2.5 py-1 text-control transition-colors {t.id === tab ? 'bg-fg/10 text-fg' : 'text-fg-muted hover:text-fg'}">{t.label}</a>
	{/each}
</nav>

{#if tab === 'folders'}<ImportFolders />{:else}<ImportFiles />{/if}
