<script lang="ts">
	import * as Table from '@pocket-id/ui/table';
	import { Button } from '@pocket-id/ui/button';
	import { api, act, ago } from '$lib/api';
	import { isAdmin } from '$lib/session.svelte';
	import { loadItems, itemTitles } from '$lib/items.svelte';

	type Entry = { id: number; itemId: number; title: string; indexer?: string; reason?: string; at: string; actor: string };
	let rows = $state<Entry[] | null>(null);
	const load = () => api<Entry[]>('GET', '/blocklist').then((v) => (rows = v));
	$effect(() => {
		load();
		loadItems();
	});
</script>

<h1 class="text-display-s font-semibold tracking-tight">Blocklist</h1>
<Table.Root class="mt-6">
	<Table.Header>
		<Table.Row>
			<Table.Head>Release</Table.Head>
			<Table.Head>Item</Table.Head>
			<Table.Head>Reason</Table.Head>
			<Table.Head>When</Table.Head>
			<Table.Head></Table.Head>
		</Table.Row>
	</Table.Header>
	<Table.Body>
		{#each rows ?? [] as b (b.id)}
			<Table.Row>
				<Table.Cell class="max-w-md"><div class="truncate" title={b.title}>{b.title}</div><div class="text-caption text-fg-muted">{b.indexer}</div></Table.Cell>
				<Table.Cell><a href="/item/{b.itemId}" class="hover:underline">{itemTitles()[b.itemId] ?? b.itemId}</a></Table.Cell>
				<Table.Cell class="text-fg-muted">{b.reason}</Table.Cell>
				<Table.Cell class="whitespace-nowrap text-fg-muted">{ago(b.at)}</Table.Cell>
				<Table.Cell class="text-right">
					{#if isAdmin()}<Button size="sm" variant="ghost" onclick={() => act(() => api('DELETE', '/blocklist/' + b.id).then(load), 'Removed from blocklist')}>Remove</Button>{/if}
				</Table.Cell>
			</Table.Row>
		{:else}
			<Table.Row><Table.Cell colspan={5} class="py-10 text-center text-fg-muted">{rows ? 'The blocklist is empty.' : 'Loading…'}</Table.Cell></Table.Row>
		{/each}
	</Table.Body>
</Table.Root>
