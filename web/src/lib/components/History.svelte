<script lang="ts">
	import * as Table from '@pocket-id/ui/table';
	import { Button } from '@pocket-id/ui/button';
	import { api, ago } from '$lib/api';
	import { onChange, throttle } from '$lib/events.svelte';

	type Entry = { id: number; at: string; actor: string; actorName?: string; action: string; itemId?: number; data: Record<string, unknown> };
	let { query = '', items = {}, live = false }: { query?: string; items?: Record<number, string>; live?: boolean } = $props();

	let rows = $state<Entry[]>([]);
	let more = $state(false);

	async function load(before?: number) {
		const page = await api<Entry[]>('GET', `/history?limit=50${query}${before ? '&before=' + before : ''}`);
		rows = before ? [...rows, ...page] : page;
		more = page.length === 50;
	}
	$effect(() => {
		load();
	});
	// live (the History page): new rows show at the top, unless older pages are open
	const reloadSoon = throttle(() => rows.length <= 50 && load(), 1000);
	$effect(() => (live ? onChange(reloadSoon) : undefined));

	// readable names for the actions; the raw name (used by the action filter) is the tooltip
	const labels: Record<string, string> = {
		'series.added': 'Series added',
		'movie.added': 'Movie added',
		'series.deleted': 'Series deleted',
		'movie.deleted': 'Movie deleted',
		'series.refreshed': 'Metadata refreshed',
		'movie.refreshed': 'Metadata refreshed',
		'series.reidentified': 'Re-identified',
		'movie.reidentified': 'Re-identified',
		'series.moved': 'Folder moved',
		'movie.moved': 'Folder moved',
		'item.settings': 'Settings changed',
		'season.monitored': 'Season monitoring',
		'episode.monitored': 'Episode monitoring',
		'release.grabbed': 'Grabbed',
		'release.failed': 'Marked as failed',
		'download.imported': 'Download imported',
		'download.failed': 'Download failed',
		'download.removed': 'Download removed',
		'download.retried': 'Import retried',
		'file.imported': 'File imported',
		'file.recorded': 'File found on disk',
		'file.renamed': 'File renamed',
		'file.reassigned': 'File reassigned',
		'file.removed': 'File removed',
		'blocklist.removed': 'Removed from blocklist',
		'ui.background.set': 'Background changed',
		'ui.background.removed': 'Background removed'
	};

	const details = (d: Record<string, unknown>) =>
		Object.entries(d ?? {})
			.filter(([, v]) => v !== null && v !== '' && typeof v !== 'object')
			.map(([k, v]) => `${k}: ${v}`)
			.join(' · ');
</script>

<Table.Root>
	<Table.Header>
		<Table.Row>
			<Table.Head>When</Table.Head>
			<Table.Head>Action</Table.Head>
			{#if Object.keys(items).length}<Table.Head>Item</Table.Head>{/if}
			<Table.Head>Details</Table.Head>
			<Table.Head>By</Table.Head>
		</Table.Row>
	</Table.Header>
	<Table.Body>
		{#each rows as h (h.id)}
			<Table.Row>
				<Table.Cell class="whitespace-nowrap text-fg-muted" title={h.at}>{ago(h.at)}</Table.Cell>
				<Table.Cell class="whitespace-nowrap" title={h.action}>{labels[h.action] ?? h.action}</Table.Cell>
				{#if Object.keys(items).length}
					<Table.Cell>{#if h.itemId && items[h.itemId]}<a class="hover:underline" href="/item/{h.itemId}">{items[h.itemId]}</a>{/if}</Table.Cell>
				{/if}
				<Table.Cell class="max-w-xl truncate text-caption text-fg-muted" title={details(h.data)}>{details(h.data)}</Table.Cell>
				<Table.Cell class="whitespace-nowrap">{h.actorName || h.actor}</Table.Cell>
			</Table.Row>
		{:else}
			<Table.Row><Table.Cell colspan={5} class="py-8 text-center text-fg-muted">No history.</Table.Cell></Table.Row>
		{/each}
	</Table.Body>
</Table.Root>
{#if more}<Button variant="ghost" class="mt-2" onclick={() => load(rows.at(-1)?.id)}>Load more</Button>{/if}
