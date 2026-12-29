<script lang="ts">
	import { goto } from '$app/navigation';
	import * as Table from '@pocket-id/ui/table';
	import { Button } from '@pocket-id/ui/button';
	import { Badge } from '@pocket-id/ui/badge';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { Label } from '@pocket-id/ui/label';
	import { api, act, ago } from '$lib/api';
	import { isAdmin } from '$lib/session.svelte';
	import { loadItems, itemTitles } from '$lib/items.svelte';
	import { pollActivity } from '$lib/ui.svelte';
	import { onChange, isDownload } from '$lib/events.svelte';
	import Confirm from '$lib/components/Confirm.svelte';
	import DownloadProgress, { status, byProgress, type QueueEntry } from '$lib/components/DownloadProgress.svelte';
	import { toast } from 'svelte-sonner';
	import IconRemove from '~icons/solar/close-linear';

	type Entry = QueueEntry;
	let rows = $state<Entry[] | null>(null);
	let removing = $state<Entry[]>([]);
	let confirm = $state(false);
	let blocklist = $state(true);
	let research = $state(true);
	let selected = $state<number[]>([]);

	// selection drops downloads that left the queue; the sidebar's queue count is refreshed with the table
	const load = () =>
		api<Entry[]>('GET', '/queue').then((v) => ((rows = v.sort(byProgress)), (selected = selected.filter((id) => v.some((e) => e.id === id))), pollActivity()));
	const allSelected = $derived(!!rows?.length && selected.length === rows.length);
	const toggle = (id: number, on: boolean) => (selected = on ? [...selected, id] : selected.filter((x) => x !== id));
	const ask = (es: Entry[]) => ((removing = es), (confirm = true));

	async function remove() {
		const es = removing, search = research && blocklist;
		let failed = 0;
		await act(async () => {
			for (const e of es) {
				try {
					await api('DELETE', `/queue/${e.id}?blocklist=${blocklist}&search=${search}`);
				} catch {
					failed++;
				}
			}
			if (failed === es.length) throw new Error('nothing removed');
		}, undefined, es.length > 1 ? `Removing ${es.length} downloads…` : 'Removing…');
		const done = es.length - failed;
		if (done) toast.success(`Removed ${done === 1 ? es[0].title : done + ' downloads'}${search ? '; searching for replacements' : ''}`);
		selected = selected.filter((id) => !es.some((e) => e.id === id));
		load();
	}
	$effect(() => {
		load();
		loadItems();
		const t = setInterval(load, 10000);
		return () => clearInterval(t);
	});
	// grabs, imports, failures and removals show at once; the poll above keeps the progress current
	$effect(() => onChange((c) => (!c || isDownload(c)) && load()));

	// completed downloads ratatosk could not import: retried together
	const stuck = $derived((rows ?? []).filter((e) => e.state === 'completed' && e.error && !e.error.startsWith('waiting: ')));
	async function retryAll() {
		const es = stuck;
		let failed = 0;
		for (const e of es) await api('POST', `/queue/${e.id}/retry`, undefined, { quiet: true }).catch(() => failed++);
		if (failed) toast.error(`${failed} of ${es.length} could not be retried`);
		else toast.success(es.length === 1 ? 'Import will be retried' : `${es.length} imports will be retried`);
		load();
	}
</script>

<div class="flex items-center gap-3">
	<h1 class="text-display-s font-semibold tracking-tight">Queue</h1>
	{#if isAdmin() && stuck.length > 1}
		<Button size="sm" variant="ghost" class="ml-auto" onclick={retryAll}>Retry {stuck.length} imports</Button>
	{/if}
	{#if isAdmin() && selected.length}
		<Button size="sm" variant="ghost" class="{stuck.length > 1 ? '' : 'ml-auto'} text-danger-fg" onclick={() => ask(rows!.filter((e) => selected.includes(e.id)))}>
			Remove {selected.length} selected
		</Button>
	{/if}
</div>
<Table.Root class="mt-6">
	<Table.Header>
		<Table.Row>
			{#if isAdmin()}
				<Table.Head class="w-8">
					<Checkbox checked={allSelected} indeterminate={selected.length > 0 && !allSelected} aria-label="Select all"
						onCheckedChange={(on) => (selected = on ? (rows ?? []).map((e) => e.id) : [])} />
				</Table.Head>
			{/if}
			<Table.Head>Release</Table.Head>
			<Table.Head>Item</Table.Head>
			<Table.Head>State</Table.Head>
			<Table.Head>Progress</Table.Head>
			<Table.Head></Table.Head>
		</Table.Row>
	</Table.Header>
	<Table.Body>
		{#each rows ?? [] as e (e.id)}
			{@const st = status(e)}
			<Table.Row>
				{#if isAdmin()}
					<Table.Cell class="w-8"><Checkbox checked={selected.includes(e.id)} aria-label="Select" onCheckedChange={(on) => toggle(e.id, on)} /></Table.Cell>
				{/if}
				<Table.Cell class="max-w-64">
					<div class="truncate font-medium" title={`${e.title}\ngrabbed ${ago(e.grabbedAt)}${e.grabbedBy ? ' by ' + e.grabbedBy : ''}`}>{e.title}</div>
					<div class="truncate text-caption text-fg-muted">
						{e.quality ?? ''} ·
						{#if e.clientUrl}<a href={e.clientUrl} target="_blank" rel="noreferrer" class="hover:text-fg hover:underline">{e.client} ↗</a>{:else}{e.client}{/if}
						{e.indexer ? ' · ' + e.indexer : ''}
					</div>
				</Table.Cell>
				<Table.Cell class="max-w-40 truncate">{#if e.itemId}<a href="/item/{e.itemId}" class="hover:underline" title={itemTitles()[e.itemId]}>{itemTitles()[e.itemId] ?? e.itemId}</a>{/if}</Table.Cell>
				<Table.Cell class="w-24 whitespace-nowrap"><Badge variant={st.tone}>{st.label}</Badge></Table.Cell>
				<Table.Cell class="w-36 max-w-36">
					<DownloadProgress entry={e} />
				</Table.Cell>
				<Table.Cell class="text-right whitespace-nowrap">
					{#if isAdmin()}
						{#if e.state === 'completed'}
							<Button size="sm" variant="ghost" onclick={() => act(() => api('POST', `/queue/${e.id}/retry`).then(load), 'Import will be retried')}>Retry</Button>
							<Button size="sm" variant="ghost" onclick={() => goto('/import?downloadId=' + e.id)}>Manual import</Button>
						{/if}
						<Button size="icon-sm" variant="ghost" class="text-danger-fg" aria-label="Remove" title="Remove" onclick={() => ask([e])}><IconRemove /></Button>
					{/if}
				</Table.Cell>
			</Table.Row>
		{:else}
			<Table.Row><Table.Cell colspan={6} class="py-10 text-center text-fg-muted">{rows ? 'Nothing in the queue.' : 'Loading…'}</Table.Cell></Table.Row>
		{/each}
	</Table.Body>
</Table.Root>

<Confirm bind:open={confirm} title={removing.length > 1 ? `Remove ${removing.length} downloads?` : 'Remove download?'} action="Remove" destructive onconfirm={remove}>
	{#if removing.length === 1}
		<span class="break-all">{removing[0].title} is removed from {removing[0].client} with its files.</span>
	{:else}
		<span>{removing.length} downloads are removed from their download clients with their files.</span>
	{/if}
	<Label class="mt-3 flex items-center gap-2"><Checkbox bind:checked={blocklist} /> Blocklist the release</Label>
	<Label class="mt-2 flex items-center gap-2"><Checkbox bind:checked={research} disabled={!blocklist} /> Search for a replacement</Label>
</Confirm>
