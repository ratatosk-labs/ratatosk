<script lang="ts" module>
	import type { Found } from '$lib/components/MediaSearch.svelte';
	// what the admin identified, kept while moving between pages
	const identified = new Map<string, Found>();
</script>

<script lang="ts">
	import * as Table from '@pocket-id/ui/table';
	import * as Dialog from '@pocket-id/ui/dialog';
	import { Button } from '@pocket-id/ui/button';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { Badge } from '@pocket-id/ui/badge';
	import { Spinner } from '@pocket-id/ui/spinner';
	import { api, act, focusInput, libraries, type Kind, type Provider } from '$lib/api';
	import { isAdmin, session } from '$lib/session.svelte';
	import { paletteClass, pollActivity, activity } from '$lib/ui.svelte';
	import { invalidateItems } from '$lib/items.svelte';
	import MediaSearch from '$lib/components/MediaSearch.svelte';
	import KeyHints from '$lib/components/KeyHints.svelte';

	type Unknown = { path: string; kind?: Kind; term?: string; tvdbId?: number; tmdbId?: number };
	type Row = {
		path: string;
		kind: Kind;
		term: string;
		tvdbId?: number;
		tmdbId?: number;
		provider?: Provider; // set when the admin identified it
		match?: Found; // what the ids are
		looking: boolean;
		problem: string; // why it is not identified
		on: boolean;
	};

	let rows = $state<Row[] | null>(null);
	let importing = $state(false);
	let identifying = $state<Row | null>(null);
	let term = $state('');
	const tvdbOn = $derived(!!session.user?.tvdb);

	const name = (p: string) => p.split('/').pop() ?? p;
	const label = (k: Kind) => libraries.find((l) => l.kind === k)!.label;
	// identified: by the ids in its name, or by the admin; its match found and not in the library yet,
	// or in it but outside the roots: importing gives that item this folder
	const ready = (r: Row) => !!r.match && (!r.match.libraryId || !!r.match.outside);
	const known = $derived((rows ?? []).filter((r) => r.match || r.looking));
	const unknown = $derived((rows ?? []).filter((r) => !r.match && !r.looking));
	const picked = $derived(known.filter((r) => r.on && ready(r)));

	$effect(() => {
		if (isAdmin()) load();
	});

	async function load() {
		const us = await api<Unknown[]>('GET', '/library/unknown');
		activity.unknown = us.length; // the sidebar's dot follows at once
		rows = us
			.filter((u) => u.kind)
			.map((u) => {
				const f = identified.get(u.path);
				const ids = !!u.tmdbId || (u.kind !== 'movie' && !!u.tvdbId);
				return { path: u.path, kind: u.kind!, term: u.term ?? '', tvdbId: f?.tvdbId ?? u.tvdbId, tmdbId: f?.tmdbId ?? u.tmdbId,
					provider: f?.provider, match: f, looking: !f && ids, problem: ids ? '' : 'no TVDB or TMDB id in its name', on: true };
			});
		// look the ids up a few at a time
		const todo = rows.filter((r) => r.looking);
		await Promise.all(Array.from({ length: 4 }, async () => {
			for (let r = todo.shift(); r; r = todo.shift()) await lookup(r);
		}));
	}

	async function lookup(r: Row) {
		const movie = r.kind === 'movie';
		const [idTerm, provider] = movie ? [`tmdb:${r.tmdbId}`, 'tmdb'] : r.tvdbId ? [`tvdb:${r.tvdbId}`, tvdbOn ? 'tvdb' : 'tmdb'] : [`tmdb:${r.tmdbId}`, 'tmdb'];
		const [src, id] = idTerm.split(':');
		const what = `${src === 'tvdb' ? 'TheTVDB' : 'TMDB'} id ${id}`;
		try {
			const fs = await api<Found[]>('GET', `/lookup?kind=${movie ? 'movie' : 'series'}&provider=${provider}&term=${encodeURIComponent(idTerm)}`, undefined, { quiet: true });
			if (fs.length) r.match = fs[0];
			else r.problem = `${what} not found`;
		} catch (e) {
			r.problem = `${what}: ${e instanceof Error ? e.message : 'lookup failed'}`;
		}
		r.looking = false;
	}

	function identify(r: Row) {
		identifying = r;
		term = name(r.path).replace(/\s*(\[[^\]]*\]|\{[^}]*\})/g, '').trim();
	}
	function pick(f: Found) {
		const r = identifying!;
		identifying = null;
		identified.set(r.path, f);
		Object.assign(r, { match: f, tvdbId: f.tvdbId, tmdbId: f.tmdbId, provider: f.provider, problem: '', on: true });
	}

	async function importPicked() {
		const batch = picked;
		const body = batch.map((r) => ({ path: r.path, tvdbId: r.tvdbId, tmdbId: r.tmdbId, provider: r.provider }));
		importing = true;
		const ok = await act(() => api('POST', '/library/import', body), `Importing ${batch.length} folder${batch.length === 1 ? '' : 's'}`);
		importing = false;
		if (!ok) return;
		for (const r of batch) identified.delete(r.path);
		rows = rows!.filter((r) => !batch.includes(r));
		invalidateItems();
		pollActivity(true);
	}

	const allOn = $derived(known.filter(ready).length > 0 && known.filter(ready).every((r) => r.on));
	const setAll = (on: boolean) => known.filter(ready).forEach((r) => (r.on = on));
</script>

<p class="mt-6 max-w-2xl text-fg-muted">
	Folders in the root folders that are not in the library yet. Those whose name carries a TVDB or TMDB id, such as
	<span class="font-mono text-mono-s">[tvdbid-81189]</span>, are identified and can be imported together. Identify the others first.
	Imported items get their library's default profile, only the episodes on disk are monitored, and nothing is searched.
</p>

{#if isAdmin()}
	{#if rows === null}
		<div class="mt-8 flex justify-center"><Spinner /></div>
	{:else if !rows.length}
		<p class="mt-8 text-fg-muted">Every folder in the root folders is in the library.</p>
	{:else}
		{#if known.length}
			<div class="mt-8 flex items-end justify-between gap-4">
				<div>
					<h2 class="text-heading font-semibold">Identified</h2>
					<p class="text-caption text-fg-muted">{known.length} folder{known.length === 1 ? '' : 's'}</p>
				</div>
				<Button onclick={importPicked} disabled={!picked.length || importing}>{#if importing}<Spinner />{/if}Import {picked.length}</Button>
			</div>
			<Table.Root class="mt-3">
				<Table.Header>
					<Table.Row>
						<Table.Head class="w-8"><Checkbox checked={allOn} onCheckedChange={(v) => setAll(!!v)} aria-label="Import all" /></Table.Head>
						<Table.Head>Folder</Table.Head>
						<Table.Head>Identified as</Table.Head>
						<Table.Head class="w-28">Library</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#each known as r (r.path)}
						<Table.Row>
							<Table.Cell><Checkbox bind:checked={r.on} disabled={!ready(r)} aria-label="Import {name(r.path)}" /></Table.Cell>
							<Table.Cell class="max-w-xs"><div class="truncate font-mono text-mono-s" title={r.path}>{name(r.path)}</div></Table.Cell>
							<Table.Cell>
								{#if r.looking}
									<span class="flex items-center gap-2 text-fg-muted"><Spinner class="size-3.5" />Looking up…</span>
								{:else if r.match}
									<div class="flex flex-wrap items-center gap-2">
										<span class="font-medium">{r.match.title}</span>
										{#if r.match.year}<span class="text-fg-muted">{r.match.year}</span>{/if}
										{#if r.provider}<Badge variant="muted">identified by you</Badge>{/if}
										{#if r.match.libraryId && r.match.outside}<a class="text-caption text-fg-muted hover:underline" href="/item/{r.match.libraryId}" title="Importing points that item at this folder; its file records stay">in the library, outside the roots</a>
										{:else if r.match.libraryId}<a class="text-caption text-warning-fg hover:underline" href="/item/{r.match.libraryId}">already in the library</a>{/if}
										<button class="text-caption text-fg-muted hover:text-fg hover:underline" onclick={() => identify(r)}>Change…</button>
									</div>
								{/if}
							</Table.Cell>
							<Table.Cell class="text-fg-muted">{label(r.kind)}</Table.Cell>
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
		{/if}

		{#if unknown.length}
			<h2 class="mt-10 text-heading font-semibold">Not identified</h2>
			<p class="text-caption text-fg-muted">Identify a folder to move it to the list above.</p>
			<Table.Root class="mt-3">
				<Table.Header>
					<Table.Row>
						<Table.Head>Folder</Table.Head>
						<Table.Head>Why</Table.Head>
						<Table.Head class="w-28">Library</Table.Head>
						<Table.Head class="w-28"></Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#each unknown as r (r.path)}
						<Table.Row>
							<Table.Cell class="max-w-xs"><div class="truncate font-mono text-mono-s" title={r.path}>{name(r.path)}</div></Table.Cell>
							<Table.Cell class="text-caption text-fg-muted">{r.problem}</Table.Cell>
							<Table.Cell class="text-fg-muted">{label(r.kind)}</Table.Cell>
							<Table.Cell class="text-right"><Button size="sm" variant="secondary" onclick={() => identify(r)}>Identify…</Button></Table.Cell>
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
		{/if}
	{/if}
{/if}

<Dialog.Root open={identifying !== null} onOpenChange={(o) => !o && (identifying = null)}>
	<Dialog.Content class={paletteClass} showCloseButton={false} onOpenAutoFocus={focusInput}>
		<Dialog.Header class="sr-only">
			<Dialog.Title>Identify {identifying ? name(identifying.path) : ''}</Dialog.Title>
			<Dialog.Description>Search by title or id and pick what the folder holds.</Dialog.Description>
		</Dialog.Header>
		{#if identifying}
			<MediaSearch kind={identifying.kind === 'movie' ? 'movie' : 'series'} anime={identifying.kind === 'anime'} bind:term onpick={pick}
				provider={identifying.kind !== 'movie' && tvdbOn ? 'tvdb' : 'tmdb'}>
				{#snippet toolbar()}
					<div class="truncate px-3 pt-2 pb-1 text-caption text-fg-muted" title={identifying?.path}>
						Identify <span class="font-mono text-mono-s">{identifying ? name(identifying.path) : ''}</span>
					</div>
				{/snippet}
			</MediaSearch>
			<KeyHints hints={[['↑↓', 'navigate'], ['↵', 'pick'], ['esc', 'close']]} />
		{/if}
	</Dialog.Content>
</Dialog.Root>
