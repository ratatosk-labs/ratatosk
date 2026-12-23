<script lang="ts">
	import { page } from '$app/state';
	import * as Table from '@pocket-id/ui/table';
	import * as Select from '@pocket-id/ui/select';
	import { Button } from '@pocket-id/ui/button';
	import { Input } from '@pocket-id/ui/input';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { Spinner } from '@pocket-id/ui/spinner';
	import { api, act, size, type ItemDetail, type Kind } from '$lib/api';
	import { isAdmin } from '$lib/session.svelte';
	import { loadConfig, qualities } from '$lib/config.svelte';
	import { loadItems, itemList } from '$lib/items.svelte';
	import { toast } from 'svelte-sonner';
	import { ui, pollActivity, activity } from '$lib/ui.svelte';
	import IconDanger from '~icons/solar/danger-triangle-linear';

	type Candidate = { path: string; size: number; itemId?: number; episodeIds?: number[]; quality: { Name: string; Version: number };
		group?: string; rejections?: string[] };
	type Row = { c: Candidate; on: boolean; item: string; season: string; episodes: string[]; quality: string };
	type Grabbed = { itemId?: number; episodeIds?: number[] };

	let path = $state(page.url.searchParams.get('path') ?? '');
	const downloadId = page.url.searchParams.get('downloadId');
	let rows = $state<Row[] | null>(null);
	let loading = $state(false);
	type Unknown = { path: string; kind?: Kind; term?: string; folder?: string }; // kind: a folder directly in a root, which can be added; folder: a file's item folder
	let unknown = $state<Unknown[]>([]);
	// files inside a folder of the root are shown as that folder, with their count
	const shown = $derived.by(() => {
		const out: (Unknown & { files?: number })[] = [];
		const folders = new Map<string, Unknown & { files: number }>();
		for (const u of unknown) {
			if (!u.folder) {
				out.push(u);
				continue;
			}
			const g = folders.get(u.folder);
			if (g) g.files++;
			else {
				const n = { path: u.folder, files: 1 };
				folders.set(u.folder, n);
				out.push(n);
			}
		}
		return out;
	});
	let details = $state<Record<string, ItemDetail>>({});
	let grabbed = $state<Grabbed>({}); // what the download was grabbed as: its season is the default

	$effect(() => {
		loadConfig();
		loadItems();
		if (downloadId || path) scan();
	});
	// again when the add dialog closes: a folder added as an item leaves the list
	$effect(() => {
		if (!ui.add) loadUnknown();
	});
	// the sidebar's dot follows the list at once, not at its next poll
	const loadUnknown = () => api<Unknown[]>('GET', '/library/unknown').then((u) => ((unknown = u ?? []), (activity.unknown = unknown.length)));

	async function scan(e?: Event) {
		e?.preventDefault();
		loading = true;
		try {
			const q = downloadId && !e ? 'downloadId=' + downloadId : 'path=' + encodeURIComponent(path);
			const r = await api<{ path: string; files: Candidate[]; grabbed?: Grabbed }>('GET', '/manualimport?' + q);
			path = r.path;
			grabbed = r.grabbed ?? {};
			rows = r.files.map((c) => ({ c, on: !!c.itemId && !c.rejections?.length, item: c.itemId ? String(c.itemId) : '', season: '',
				episodes: (c.episodeIds ?? []).map(String), quality: c.quality.Name }));
			await Promise.all([...new Set(rows.filter((r) => r.item).map((r) => r.item))].map(detail));
			for (const r of rows) r.season = defaultSeason(r);
		} catch {
			rows = null;
		}
		loading = false;
	}

	async function detail(id: string) {
		if (!details[id]) details[id] = await api<ItemDetail>('GET', '/items/' + id);
	}
	const kindOf = (r: Row) => details[r.item]?.kind ?? itemList().find((i) => String(i.id) === r.item)?.kind;
	const episodesOf = (item: string) => details[item]?.seasons?.flatMap((s) => s.episodes) ?? [];
	// the season a row picks episodes from: that of its guessed episodes, else the grabbed one
	// (when the download is of this item and of one season), else none
	function defaultSeason(r: Row): string {
		const all = episodesOf(r.item);
		const own = all.find((e) => r.episodes.includes(String(e.id)));
		if (own) return String(own.season);
		if (String(grabbed.itemId ?? '') !== r.item) return '';
		const seasons = [...new Set(all.filter((e) => grabbed.episodeIds?.includes(e.id)).map((e) => e.season))];
		return seasons.length === 1 ? String(seasons[0]) : '';
	}
	const anime = (r: Row) => details[r.item]?.seriesType === 'anime';
	const epNo = (n: number) => 'E' + String(n).padStart(2, '0');
	// the episodes picked, short: "E05", "E05–E06", "E05 +2"
	function picked(r: Row): string {
		const es = episodesOf(r.item).filter((e) => r.episodes.includes(String(e.id)));
		if (!es.length) return 'Episode…';
		if (es.length === 1) return epNo(es[0].number);
		if (es.length === 2) return `${epNo(es[0].number)}–${epNo(es[1].number)}`;
		return `${epNo(es[0].number)} +${es.length - 1}`;
	}
	// switching season drops episodes picked in another
	function setSeason(r: Row, s: string) {
		r.season = s;
		const keep = new Set(episodesOf(r.item).filter((e) => String(e.season) === s).map((e) => String(e.id)));
		r.episodes = r.episodes.filter((id) => keep.has(id));
	}

	async function importSelected() {
		const req = rows!.filter((r) => r.on).map((r) => ({
			path: r.c.path, itemId: Number(r.item), episodeIds: kindOf(r) === 'series' ? r.episodes.map(Number) : undefined,
			quality: r.quality !== r.c.quality.Name ? { Name: r.quality, Version: 1 } : undefined,
			downloadId: downloadId ? Number(downloadId) : undefined
		}));
		let res: { paths: string[]; error?: string } | undefined;
		await act(async () => (res = await api('POST', '/manualimport', req)), undefined, 'Importing…');
		if (!res) return;
		loadUnknown();
		pollActivity();
		// imported files leave the table (with hardlinks a rescan would list them again)
		rows = rows!.filter((r) => !res!.paths.includes(r.c.path));
		const n = res.paths.length;
		toast.success(`Imported ${n} file${n === 1 ? '' : 's'}`);
		if (res.error) toast.error(res.error);
	}
	const ready = $derived((rows ?? []).filter((r) => r.on).every((r) => r.item && (kindOf(r) === 'movie' || r.episodes.length)));
</script>

<h1 class="text-display-s font-semibold tracking-tight">Manual import</h1>
<p class="mt-1 text-fg-muted">Pick a folder under the downloads folder or a root, check how each file maps, and fix what is wrong.</p>
{#if isAdmin()}
	<form class="mt-6 flex gap-2" onsubmit={scan}>
		<Input bind:value={path} placeholder="/downloads/complete/Some.Release" class="font-mono" />
		<Button type="submit" variant="secondary" disabled={loading || !path}>{#if loading}<Spinner />{/if}Scan</Button>
	</form>

	{#if rows}
		<Table.Root class="mt-6">
			<Table.Header>
				<Table.Row>
					<Table.Head class="w-8"></Table.Head>
					<Table.Head>File</Table.Head>
					<Table.Head>Item</Table.Head>
					<Table.Head>Season and episode</Table.Head>
					<Table.Head>Quality</Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each rows as r (r.c.path)}
					<Table.Row>
						<Table.Cell><Checkbox bind:checked={r.on} aria-label="Import" /></Table.Cell>
						<Table.Cell class="max-w-sm">
							<div class="truncate font-mono text-mono-s" title={r.c.path}>{r.c.path.slice(path.length).replace(/^\//, '') || r.c.path}</div>
							<div class="text-caption text-fg-muted">{size(r.c.size)}{r.c.group ? ' · ' + r.c.group : ''}</div>
							{#each r.c.rejections ?? [] as x (x)}<div class="flex items-center gap-1 text-caption text-warning-fg"><IconDanger class="size-3" />{x}</div>{/each}
						</Table.Cell>
						<Table.Cell class="w-56">
							<Select.Root type="single" bind:value={r.item} disabled={itemList().length < 2} onValueChange={(v) => ((r.episodes = []), (r.season = ""), detail(v).then(() => (r.season = defaultSeason(r))))}>
								<Select.Trigger size="sm">{itemList().find((i) => String(i.id) === r.item)?.title ?? 'Choose…'}</Select.Trigger>
								<Select.Content class="max-h-72">
									{#each itemList() as i (i.id)}<Select.Item value={String(i.id)}>{i.title} {i.year ?? ''}</Select.Item>{/each}
								</Select.Content>
							</Select.Root>
						</Table.Cell>
						<Table.Cell class="w-64">
							{#if kindOf(r) === 'series' && details[r.item]}
								<div class="flex gap-1.5">
									<Select.Root type="single" value={r.season} onValueChange={(v) => setSeason(r, v)}>
										<Select.Trigger size="sm" class="w-[7.5rem] shrink-0">{r.season === '' ? 'Season…' : r.season === '0' ? 'Specials' : 'Season ' + r.season}</Select.Trigger>
										<Select.Content class="max-h-72">
											{#each details[r.item].seasons ?? [] as s (s.number)}
												<Select.Item value={String(s.number)}>{s.number === 0 ? 'Specials' : 'Season ' + s.number}</Select.Item>
											{/each}
										</Select.Content>
									</Select.Root>
									<Select.Root type="multiple" bind:value={r.episodes}>
										<Select.Trigger size="sm" class="w-28 min-w-0" disabled={r.season === ''}>
											<span class="truncate">{picked(r)}</span>
										</Select.Trigger>
										<Select.Content class="max-h-72 w-80">
											{#each details[r.item].seasons?.find((s) => String(s.number) === r.season)?.episodes ?? [] as e (e.id)}
												<Select.Item value={String(e.id)}>
													<span class="font-mono text-mono-s">{epNo(e.number)}</span>
													{#if anime(r) && e.absolute}<span class="font-mono text-mono-s text-fg-muted">{e.absolute}</span>{/if}
													<span class="truncate">{e.title}</span>
												</Select.Item>
											{/each}
										</Select.Content>
									</Select.Root>
								</div>
							{/if}
						</Table.Cell>
						<Table.Cell class="w-44">
							<Select.Root type="single" bind:value={r.quality}>
								<Select.Trigger size="sm">{r.quality}</Select.Trigger>
								<Select.Content class="max-h-72">
									{#each qualities(kindOf(r) ?? 'series') as q (q)}<Select.Item value={q}>{q}</Select.Item>{/each}
								</Select.Content>
							</Select.Root>
						</Table.Cell>
					</Table.Row>
				{:else}
					<Table.Row><Table.Cell colspan={5} class="py-8 text-center text-fg-muted">No video files here.</Table.Cell></Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
		<div class="mt-4 flex justify-end">
			<Button onclick={importSelected} disabled={!rows.some((r) => r.on) || !ready}>Import {rows.filter((r) => r.on).length}</Button>
		</div>
	{/if}

	{#if unknown.length}
		<h2 class="mt-10 text-heading font-semibold">Unknown in root folders</h2>
		<p class="text-caption text-fg-muted">Folders and files the library does not know. Add a folder as a new item with its files (or many at once on <a class="underline hover:text-fg" href="/library-import">Library import</a>), rescan an item to pick up its files, or import them here.</p>
		<ul class="mt-3 space-y-1">
			{#each shown as u (u.path)}
				<li class="flex items-center gap-2">
					<button class="truncate font-mono text-mono-s text-fg-muted hover:text-fg hover:underline" onclick={() => ((path = u.path), scan(new Event('x')))}>{u.path}</button>
					{#if u.files}<span class="shrink-0 text-caption text-fg-muted">{u.files} file{u.files === 1 ? '' : 's'} not matched</span>{/if}
					{#if u.kind}
						<Button size="sm" variant="ghost" class="h-6 shrink-0" onclick={() => ((ui.addFrom = { path: u.path, term: u.term ?? '' }), (ui.add = u.kind!))}>Add…</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
{/if}
