<script lang="ts">
	import { Input } from '@pocket-id/ui/input';
	import History from '$lib/components/History.svelte';
	import { loadItems, itemTitles } from '$lib/items.svelte';

	let actor = $state('');
	let action = $state('');
	const query = $derived((actor ? '&actor=' + encodeURIComponent(actor) : '') + (action ? '&action=' + encodeURIComponent(action) : ''));
	$effect(() => {
		loadItems();
	});
</script>

<div class="flex flex-wrap items-center gap-2">
	<h1 class="mr-auto text-display-s font-semibold tracking-tight">History</h1>
	<Input bind:value={actor} placeholder="Actor (sub, system, api:silo)" class="w-56" />
	<Input bind:value={action} placeholder="Action (release.grabbed)" class="w-56" />
</div>
<div class="mt-6">
	{#key query}<History {query} items={itemTitles()} />{/key}
</div>
