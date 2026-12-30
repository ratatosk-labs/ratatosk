<script lang="ts">
	import { tick } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import * as Select from '@pocket-id/ui/select';
	import * as Table from '@pocket-id/ui/table';
	import * as Dialog from '@pocket-id/ui/dialog';
	import * as DropdownMenu from '@pocket-id/ui/dropdown-menu';
	import { Button } from '@pocket-id/ui/button';
	import { Badge } from '@pocket-id/ui/badge';
	import { Switch } from '@pocket-id/ui/switch';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { Input } from '@pocket-id/ui/input';
	import { Label } from '@pocket-id/ui/label';
	import { api, act, undoable, basename, date, ep, focusInput, size, kindOf, libraries, warnSkipped, providerId, type ScanResult, type Episode, type ItemDetail, type MediaFile, type Target } from '$lib/api';
	import { startSearch, pollActivity, ui, activity } from '$lib/ui.svelte';
	import { Spinner } from '@pocket-id/ui/spinner';
	import { invalidateItems, itemList } from '$lib/items.svelte';
	import { onChange, throttle } from '$lib/events.svelte';
	import MediaSearch from '$lib/components/MediaSearch.svelte';
	import { isAdmin, searching } from '$lib/session.svelte';
	import { loadConfig, profiles } from '$lib/config.svelte';
	import Poster from '$lib/components/Poster.svelte';
	import { interactive, searches } from '$lib/searches.svelte';
	import ReassignDialog from '$lib/components/ReassignDialog.svelte';
	import Confirm from '$lib/components/Confirm.svelte';
	import History from '$lib/components/History.svelte';
	import FileInfo from '$lib/components/FileInfo.svelte';
	import Langs from '$lib/components/Langs.svelte';
	import LangPick from '$lib/components/LangPick.svelte';
	import SourceDialog from '$lib/components/SourceDialog.svelte';
	import OrderAlerts from '$lib/components/OrderAlerts.svelte';
	import * as Alert from '@pocket-id/ui/alert';
	import IconWarning from '~icons/solar/danger-triangle-linear';
	import DownloadProgress, { status, amounts, type QueueEntry } from '$lib/components/DownloadProgress.svelte';
	import IconSearch from '~icons/solar/magnifer-linear';
	import IconUser from '~icons/solar/user-hand-up-linear';
	import IconMenu from '~icons/solar/menu-dots-bold';
	import IconRefresh from '~icons/solar/refresh-linear';
	import IconHistory from '~icons/solar/history-linear';
	import IconDown from '~icons/solar/alt-arrow-down-linear';
	import IconUp from '~icons/solar/alt-arrow-up-linear';
	import IconRight from '~icons/solar/alt-arrow-right-linear';
	import IconClose from '~icons/solar/close-circle-linear';
	import { toast } from 'svelte-sonner';
	import { portal } from '$lib/portal';

	const id = $derived(Number(page.params.id));
	// the library list (usually loaded already) knows the item at once: the sidebar highlights its
	// library and a header shows while the details load
	const cached = $derived(itemList().find((i) => i.id === id));
	$effect(() => {
		if (item?.id !== id) ui.library = cached ? kindOf(cached) : null;
	});
	let item = $state<ItemDetail | null>(null);
	let reassigning = $state<MediaFile | null>(null);
	let deleting = $state(false);
	let deleteFiles = $state(false);
	let deletingFile = $state<MediaFile | null>(null);
	let fileConfirm = $state(false);
	let failingFile = $state<MediaFile | null>(null);
	let failConfirm = $state(false);
	let failManyConfirm = $state(false); // the picked episodes' files
	let renames = $state<{ fileId: number; from: string; to: string }[] | null>(null);
	let renameSel = $state<number[]>([]);
	let reidentifying = $state(false);
	let sourcing = $state(false); // the metadata source dialog (series)
	let sourceGroup = $state<string | undefined>(); // the order it opens on, from an order alert
	// re-identify works on the item's own provider: a series' TMDB or TVDB id, a movie's TMDB id
	const onTVDB = $derived(item?.kind === 'series' && item.provider !== 'tmdb');
	const idOf = (r: { tvdbId?: number; tmdbId?: number }) => (onTVDB ? r.tvdbId : r.tmdbId);
	let newID = $state('');
	let reTerm = $state('');
	let moving = $state(false);
	let moveTo = $state<'series' | 'anime'>('anime');
	let moveType = $state('standard');
	let moveProfile = $state('');
	let rePicked = $state('');
	let reButton = $state<HTMLElement | null>(null);
	let historyKey = $state(0);
	let historyOpen = $state(false); // the item's history, in a dialog
	let selecting = $state(false); // episode checkboxes and the selection bar are shown
	let picked = $state<number[]>([]); // selected episodes
	let bulk = $state<{ title: string; fileIds: number[]; season?: number } | null>(null);
	let bulkConfirm = $state(false);
	let unmonitor = $state(true);
	let langSeason = $state<number | null>(null); // season of the "Select by codec or language" dialog
	let langOpen = $state(false);

	// Folded seasons. Unmonitored seasons start folded, and a series with many seasons opens with
	// only its newest one expanded. Set before a new item is shown: rendering every season of a
	// long show first and folding after took seconds.
	let folded = $state(new Set<number>());
	let foldedFor = 0;
	// Seasons whose rows were built: folding them again only hides them, so reopening is instant.
	let built = $state(new Set<number>());
	function setFolded(next: Set<number>, fresh = false) {
		folded = next;
		const open = (item?.seasons ?? []).map((s) => s.number).filter((n) => !next.has(n));
		built = new Set([...(fresh ? [] : built), ...open]);
	}
	function show(v: ItemDetail) {
		item = v; // rendered after this function, with the folds below
		ui.library = kindOf(v);
		if (v.id !== foldedFor) {
			foldedFor = v.id;
			(picked = []), (selecting = false);
			const seasons = v.seasons ?? [];
			const newest = Math.max(0, ...seasons.map((s) => s.number));
			const many = seasons.filter((s) => s.number > 0).length > 5;
			setFolded(new Set(seasons.filter((s) => !s.monitored || (many && s.number !== newest)).map((s) => s.number)), true);
		}
	}
	// files whose names no longer match the naming templates: a label offers the rename
	let renameCount = $state(0);
	const countRenames = (forId: number) =>
		isAdmin() &&
		api<unknown[]>('GET', `/items/${forId}/rename`, undefined, { quiet: true })
			.then((p) => forId === id && (renameCount = p?.length ?? 0))
			.catch(() => {});
	const load = (quiet = false) =>
		api<ItemDetail>('GET', '/items/' + id, undefined, { quiet }).then((v) => (show(v), countRenames(v.id)));
	$effect(() => {
		load();
		loadConfig();
	});

	// this item's downloads in the queue: shown in place of an episode's (or the movie's) file while they run;
	// polled every 10 s while there are any, else every 30 s. One that leaves the queue was imported
	// (or removed), so the item is loaded again. A search starting or ending checks at once: its grab
	// shows without waiting for the next round.
	let queue = $state<QueueEntry[]>([]);
	let queueFor = 0; // the item queue belongs to
	$effect(() => {
		const item = id;
		searchTargets.length; // re-run (poll now) when a search starts or ends
		let timer: ReturnType<typeof setTimeout>;
		let stopped = false;
		const poll = async () => {
			const all = await api<QueueEntry[]>('GET', '/queue', undefined, { quiet: true }).catch(() => null);
			if (stopped) return;
			if (all) {
				const mine = all.filter((q) => q.itemId === item);
				if (queue.some((q) => !mine.some((m) => m.id === q.id))) reload();
				queue = mine;
			}
			timer = setTimeout(poll, queue.length ? 10000 : 30000);
		};
		if (queueFor !== item) (queue = []), (queueFor = item);
		poll();
		return () => ((stopped = true), clearTimeout(timer));
	});
	const downloadOf = (epId: number) => queue.find((q) => q.episodeIds?.includes(epId));
	// searches running for this item: automatic ones (tasks, anyone's) and interactive ones
	const searchTargets = $derived([
		...activity.tasks.filter((t) => !t.finished && t.target?.itemId === id).map((t) => t.target!),
		...searches.list.filter((s) => s.running && s.target.itemId === id).map((s) => s.target)
	]);
	// whether a running search covers the episode: by id, by season, or the whole item
	const searchingFor = (e: Episode) =>
		searchTargets.some((t) =>
			t.episodeId ? t.episodeId === e.id : t.episodeIds?.length ? t.episodeIds.includes(e.id) : t.season !== undefined ? t.season === e.season : true
		);

	const files = $derived(new Map((item?.files ?? []).map((f) => [f.id, f])));
	const fold = (n: number) => setFolded(new Set(folded.has(n) ? [...folded].filter((x) => x !== n) : [...folded, n]));
	const allFolded = $derived((item?.seasons ?? []).every((s) => folded.has(s.number)));
	const foldAll = () => setFolded(new Set(allFolded ? [] : (item?.seasons ?? []).map((s) => s.number)));
	// a click on the season header folds it, unless it hit one of its controls
	const headerClick = (e: MouseEvent, n: number) => !(e.target as HTMLElement).closest('button, a, input') && fold(n);
	const reload = () => (load(), historyKey++);
	// live: this item's history rows (an import, rename or delete elsewhere) reload it; deleted, the page leaves
	// quiet: a background reload that fails (the item just went) shows no error
	const reloadSoon = throttle(() => (load(true).catch(() => {}), historyKey++), 1000);
	$effect(() => {
		const at = id;
		return onChange((c) => {
			if (c && c.itemId !== at) return;
			if (c?.action.endsWith('.deleted') && item?.id === at) goto(libraries.find((l) => l.kind === kindOf(item!))!.href);
			else reloadSoon();
		});
	});
	const pick = (epId: number, on: boolean) => (picked = on ? [...picked, epId] : picked.filter((x) => x !== epId));
	// a season's checkbox picks all its episodes, or none when all are picked
	const pickSeason = (eps: Episode[], on: boolean) => {
		const ids = eps.map((e) => e.id);
		picked = on ? [...new Set([...picked, ...ids])] : picked.filter((x) => !ids.includes(x));
	};
	const fileIdsOf = (eps: Episode[]) => [...new Set(eps.flatMap((e) => (e.fileId ? [e.fileId] : [])))];
	const pickedEpisodes = $derived((item?.seasons ?? []).flatMap((s) => s.episodes).filter((e) => picked.includes(e.id)));
	const pickedWithFiles = $derived(pickedEpisodes.filter((e) => e.fileId));
	const bulkSize = $derived((bulk?.fileIds ?? []).reduce((n, f) => n + (files.get(f)?.size ?? 0), 0));

	// marks the picked episodes' files as failed and searches again for them all
	async function failPicked() {
		const fileIds = fileIdsOf(pickedWithFiles);
		await act(async () => {
			const r = await api<{ failed: number; skipped: string[]; error?: string }>('POST', `/items/${id}/fail-files`, { fileIds });
			if (r.skipped.length) toast.warning(`${r.skipped.length} file${r.skipped.length === 1 ? '' : 's'} without a release name not marked: delete ${r.skipped.length === 1 ? 'it' : 'them'} instead`);
			if (r.error) toast.error(r.error);
			if (r.failed) toast.success(`Marked ${r.failed} file${r.failed === 1 ? '' : 's'} as failed; searching again`);
			picked = [];
			reload();
			pollActivity(true);
		});
	}

	function askDelete(title: string, eps: Episode[], season?: number) {
		bulk = { title, fileIds: fileIdsOf(eps), season };
		unmonitor = true;
		bulkConfirm = true;
	}
	async function deleteBulk() {
		const b = bulk!;
		let res: { deleted: number; error?: string } | undefined;
		await act(async () => {
			if (b.season !== undefined && unmonitor) await api('PUT', `/items/${id}/seasons/${b.season}`, { monitored: false });
			res = await api('POST', `/items/${id}/files/delete`, { fileIds: b.fileIds, unmonitor });
		}, undefined, `Deleting ${b.fileIds.length} file${b.fileIds.length === 1 ? '' : 's'}…`);
		const touched = (item?.seasons ?? []).filter((s) => s.episodes.some((e) => e.fileId && b.fileIds.includes(e.fileId))).map((s) => s.number);
		(picked = []), (selecting = false);
		historyKey++;
		await load();
		if (!res) return;
		toast.success(`Deleted ${res.deleted} file${res.deleted === 1 ? '' : 's'}`);
		if (res.error) return void toast.error(res.error);
		// fold seasons left with nothing monitored
		const done = (item?.seasons ?? []).filter((s) => touched.includes(s.number) && !s.episodes.some((e) => e.monitored));
		setFolded(new Set([...folded, ...done.map((s) => s.number)]));
	}

	const patch = (body: Record<string, unknown>, done: string) => act(() => api('PATCH', '/items/' + id, body).then(reload), done);
	// series changes that are easy to undo: the toast puts back what was there
	const undoPatch = (body: Record<string, unknown>, before: Record<string, unknown>, done: string) =>
		undoable(() => api('PATCH', '/items/' + id, body).then(reload), done, () => api('PATCH', '/items/' + id, before).then(reload));
	// a season switch sets its episodes: undo restores each one
	function monitorSeason(s: { number: number; monitored: boolean; episodes: Episode[] }, on: boolean) {
		const was = s.monitored, eps = s.episodes.map((e) => [e.id, e.monitored] as const);
		const put = (m: boolean) => api('PUT', `/items/${id}/seasons/${s.number}`, { monitored: m });
		undoable(() => put(on).then(reload), `${s.number === 0 ? 'Specials' : 'Season ' + s.number} ${on ? 'monitored' : 'unmonitored'}`, async () => {
			await put(was);
			for (const [e, m] of eps) if (m !== was) await api('PUT', `/episodes/${e}`, { monitored: m });
			reload();
		});
	}
	const search = (t: Target) => act(() => startSearch(t));
	const showInteractive = (t: Target) => act(() => interactive(t));
	const aired = (e: Episode) => !!e.airDateUtc && new Date(e.airDateUtc) < new Date();

	async function openRename() {
		renames = await api('GET', `/items/${id}/rename`);
		renameSel = renames!.map((r) => r.fileId);
	}
	async function rename() {
		if (await act(() => api('POST', `/items/${id}/rename`, { fileIds: renameSel }), 'Files renamed')) {
			renames = null;
			reload();
		}
	}
	async function openMove() {
		const cfg = await loadConfig();
		const current = kindOf(item!) as 'series' | 'anime';
		moveTo = current === 'anime' ? 'series' : 'anime';
		moveType = item!.seriesType === 'daily' ? 'daily' : 'standard';
		moveProfile = moveTo === 'anime' ? cfg.defaults.AnimeProfile : cfg.defaults.SeriesProfile;
		moving = true;
	}
	async function move() {
		const body = { seriesType: moveTo === 'anime' ? 'anime' : moveType, profile: moveProfile };
		const label = moveTo === 'anime' ? 'Anime' : 'Series';
		if (await act(() => api('POST', `/items/${id}/move`, body), 'Moved to ' + label, 'Moving…')) {
			moving = false;
			invalidateItems();
			reload();
		}
	}
	async function reidentify() {
		if (await act(() => api('POST', `/items/${id}/reidentify`, { id: Number(newID) }), 'Re-identified', 'Re-identifying…')) {
			invalidateItems();
			reidentifying = false;
			reload();
		}
	}
	async function remove() {
		if (await act(() => api('DELETE', `/items/${id}?deleteFiles=${deleteFiles}`), 'Deleted ' + item?.title)) {
			invalidateItems();
			goto(libraries.find((l) => l.kind === kindOf(item!))!.href);
		}
	}
</script>

<!-- Esc leaves select mode, unless a dialog or menu is open (Esc closes that first) -->
<svelte:window
	onkeydown={(ev) => {
		if (ev.key === 'Escape' && selecting && !ev.defaultPrevented && !document.querySelector('[role="dialog"], [role="alertdialog"], [role="menu"]'))
			(selecting = false), (picked = []);
	}}
/>

{#if item && item.id === id}
	{@const it = item}
	{@const lib = libraries.find((l) => l.kind === kindOf(it))!}
	<a href={lib.href} class="mb-4 inline-block text-caption text-fg-muted hover:text-fg">← {lib.label}</a>
	<div class="flex flex-col gap-6 sm:flex-row">
		<Poster src={it.meta.poster} title={it.title} class="w-40 shrink-0 self-start shadow-sm" />
		<div class="min-w-0 flex-1">
			<h1 class="text-display-s font-semibold tracking-tight">{it.title} <span class="text-fg-muted">{it.year ?? ''}</span></h1>
			<div class="mt-2 flex flex-wrap gap-1.5">
				<Badge variant="outline">{it.kind === 'movie' ? 'movie' : it.seriesType}</Badge>
				{#if it.status}<Badge variant="outline">{it.status}</Badge>{/if}
				{#if it.meta.network}<Badge variant="outline">{it.meta.network}</Badge>{/if}
				<Badge variant="outline">{it.profile}</Badge>
				<Badge variant="mono" title={it.episodeGroup ? 'Follows a TMDB episode group' : undefined}>{providerId(it)}{it.episodeGroup ? ' · episode group' : ''}</Badge>
				{#if it.tvdbNumbering}<Badge variant="outline" title="TMDB numbers this series as TheTVDB does (checked against XEM), so XEM's scene numbering and names apply">XEM</Badge>{/if}
				<Badge variant={it.monitored ? 'success' : 'muted'}>{it.monitored ? 'Monitored' : 'Unmonitored'}</Badge>
				{#if renameCount && isAdmin()}
					<button onclick={openRename} title="The folder or file names no longer match the naming templates"><Badge variant="warning">{renameCount} to rename</Badge></button>
				{/if}
			</div>
			{#if it.meta.overview}<p class="mt-3 max-w-3xl text-body text-fg-muted">{it.meta.overview}</p>{/if}
			<p class="mt-2 font-mono text-mono-s text-fg-subtle">{it.path} · {size(it.size)}</p>
			{#if it.provider === 'tvdb'}<p class="mt-1 text-caption text-fg-muted">Metadata provided by <a href="/about" class="underline">TheTVDB</a></p>{/if}
			{#if it.releaseDates}
				<p class="mt-1 text-caption text-fg-muted">
					Cinema {date(it.releaseDates.cinema)} · Digital {date(it.releaseDates.digital)} · Physical {date(it.releaseDates.physical)}
				</p>
			{/if}
			{#if it.outside}
				<Alert.Root variant="warning" class="mt-4 max-w-3xl">
					<IconWarning />
					<Alert.Title>Outside the library roots</Alert.Title>
					<Alert.Description>
						<p class="text-caption">
							Its folder is in no root of the config, so it is left alone: not scanned, searched or grabbed, and its files are not
							renamed or deleted. Its records are kept. It clears when the config puts the folder in a root again, when its library's
							root holds a folder of the same name, or when its folder is imported on the Import page.
						</p>
					</Alert.Description>
				</Alert.Root>
			{/if}
			{#if it.kind === 'series'}<OrderAlerts item={it} onopen={(g) => ((sourceGroup = g), (sourcing = true))} onchanged={reload} />{/if}

			{#if isAdmin()}
				<div class="mt-4 flex flex-wrap items-center gap-2">
					<Label class="mr-2 flex items-center gap-2">
						<Switch checked={it.monitored} onCheckedChange={(v) => undoPatch({ monitored: v }, { monitored: !v }, v ? 'Monitored' : 'Unmonitored')} /> Monitored
					</Label>
					<Select.Root type="single" value={it.profile} disabled={profiles(kindOf(it)).length < 2 && profiles(kindOf(it)).includes(it.profile)}
						onValueChange={(v) => undoPatch({ profile: v }, { profile: it.profile }, 'Profile set to ' + v)}>
						<Select.Trigger size="sm" class="w-auto min-w-40" title="Quality profile">
							<span class="text-fg-muted">Profile</span> {it.profile}
						</Select.Trigger>
						<Select.Content>{#each profiles(kindOf(it)) as p (p)}<Select.Item value={p}>{p}</Select.Item>{/each}</Select.Content>
					</Select.Root>
					{#if searching()}<Button size="sm" onclick={() => search({ itemId: id })}><IconSearch /> Search{it.kind === 'series' ? ' monitored' : ''}</Button>{/if}
					{#if it.kind === 'movie' && searching()}
						<Button size="sm" variant="secondary" onclick={() => showInteractive({ itemId: id })}><IconUser /> Interactive</Button>
					{/if}
					<!-- Refresh and the menu wrap together: the menu never sits alone on a line -->
					<div class="flex items-center gap-2">
					<Button size="sm" variant="secondary" onclick={() => act(() => api('POST', `/items/${id}/refresh`).then(reload), 'Metadata refreshed', 'Refreshing metadata…')}>
						<IconRefresh /> Refresh
					</Button>
					<DropdownMenu.Root>
						<DropdownMenu.Trigger>
							{#snippet child({ props })}<Button {...props} size="icon-sm" variant="ghost" aria-label="More"><IconMenu /></Button>{/snippet}
						</DropdownMenu.Trigger>
						<DropdownMenu.Content align="end">
							<DropdownMenu.Item onclick={() => (historyOpen = true)}>History</DropdownMenu.Item>
							<DropdownMenu.Item onclick={() => act(() => api<ScanResult>('POST', `/items/${id}/rescan`).then((r) => (reload(), warnSkipped(r))), 'Rescanned', 'Scanning the folder…')}>Rescan disk</DropdownMenu.Item>
							<DropdownMenu.Item onclick={openRename}>Rename…</DropdownMenu.Item>
							{#if it.kind === 'series'}
								<DropdownMenu.Item onclick={() => ((selecting = !selecting), (picked = []))}>{selecting ? 'Stop selecting' : 'Select episodes…'}</DropdownMenu.Item>
								<DropdownMenu.Item onclick={openMove}>Move to library…</DropdownMenu.Item>
								<DropdownMenu.Item title="Monitor only the episodes with files, and the seasons that hold them"
									onclick={() => act(() => api('POST', `/items/${id}/monitor-on-disk`).then(reload), 'Monitoring the episodes on disk')}>Monitor episodes on disk</DropdownMenu.Item>
							{/if}
							{#if it.seriesType === 'standard' || it.seriesType === 'daily'}
								{@const other = it.seriesType === 'daily' ? 'standard' : 'daily'}
								<DropdownMenu.Item onclick={() => patch({ seriesType: other }, 'Type set to ' + other)}>Make it a {other} series</DropdownMenu.Item>
							{/if}
							{#if it.kind === 'series'}<DropdownMenu.Item onclick={() => ((sourceGroup = undefined), (sourcing = true))}>Metadata source…</DropdownMenu.Item>{/if}
							<DropdownMenu.Item onclick={() => ((newID = ''), (reTerm = it.title), (reidentifying = true))}>Re-identify…</DropdownMenu.Item>
							<DropdownMenu.Separator />
							<DropdownMenu.Item class="text-danger-fg" onclick={() => ((deleteFiles = false), (deleting = true))}>Delete…</DropdownMenu.Item>
						</DropdownMenu.Content>
					</DropdownMenu.Root>
					</div>
				</div>
			{:else}
				<Button size="sm" variant="secondary" class="mt-4" onclick={() => (historyOpen = true)}><IconHistory /> History</Button>
			{/if}
		</div>
	</div>

	{#if (it.seasons?.length ?? 0) > 1}
		<div class="mt-8 flex justify-end">
			<Button size="sm" variant="ghost" onclick={foldAll}>
				{#if allFolded}<IconDown /> Expand all{:else}<IconUp /> Collapse all{/if}
			</Button>
		</div>
	{/if}
	{#each [...(it.seasons ?? [])].reverse() as s (s.number)}
		{@const open = !folded.has(s.number)}
		<section class="{(it.seasons?.length ?? 0) > 1 ? 'mt-3' : 'mt-8'} rounded-xl border border-border bg-fg/3">
			<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions (the chevron button is the keyboard way) -->
			<div class="flex cursor-pointer flex-wrap items-center gap-3 px-4 py-3 {open ? 'border-b border-border' : ''}" onclick={(e) => headerClick(e, s.number)}>
				<button class="-ml-1 text-fg-muted hover:text-fg" aria-expanded={open} aria-label={open ? 'Collapse season' : 'Expand season'} onclick={() => fold(s.number)}>
					{#if open}<IconDown class="size-4" />{:else}<IconRight class="size-4" />{/if}
				</button>
				<!-- selecting swaps the season switch for a checkbox (as wide) that picks all its episodes -->
				{#if isAdmin() && selecting}
					{@const n = s.episodes.filter((e) => picked.includes(e.id)).length}
					<div class="flex w-9 justify-center">
						<Checkbox checked={n > 0 && n === s.episodes.length} indeterminate={n > 0 && n < s.episodes.length} aria-label="Select season"
							onCheckedChange={(on) => pickSeason(s.episodes, on)} />
					</div>
				{:else if isAdmin()}
					<Switch size="sm" checked={s.monitored} aria-label="Monitor season" disabled={!it.monitored} title={it.monitored ? undefined : 'The series is not monitored'}
						onCheckedChange={(v) => monitorSeason(s, v)} />
				{/if}
				<h2 class="text-heading font-semibold">{s.number === 0 ? 'Specials' : 'Season ' + s.number}</h2>
				<span class="text-caption text-fg-muted">{s.episodes.filter((e) => e.fileId).length}/{s.episodes.length}{#if s.episodes.some((e) => e.fileId)}<span class="mx-1.5 text-fg-subtle">·</span>{size(fileIdsOf(s.episodes).reduce((n, f) => n + (files.get(f)?.size ?? 0), 0))}{/if}</span>
				{#if isAdmin()}
					<div class="ml-auto flex gap-1">
						{#if searching()}
						<Button size="sm" variant="ghost" onclick={() => search({ itemId: id, season: s.number })}><IconSearch /> Search</Button>
						<Button size="sm" variant="ghost" onclick={() => showInteractive({ itemId: id, season: s.number })}>
							<IconUser /> Interactive
						</Button>
						{/if}
						<DropdownMenu.Root>
							<DropdownMenu.Trigger>
								{#snippet child({ props })}<Button {...props} size="icon-sm" variant="ghost" aria-label="Season actions"><IconMenu /></Button>{/snippet}
							</DropdownMenu.Trigger>
							<DropdownMenu.Content align="end">
								{#if s.number > 0 && searching()}
									<DropdownMenu.Item onclick={() => search({ itemId: id, season: s.number, packs: true })}>Search season packs only</DropdownMenu.Item>
									<DropdownMenu.Separator />
								{/if}
								<DropdownMenu.Item disabled={!s.episodes.some((e) => e.fileId)}
									onclick={() => ((selecting = true), (picked = [...new Set([...picked, ...s.episodes.filter((e) => e.fileId).map((e) => e.id)])]))}>Select episodes with files</DropdownMenu.Item>
								<DropdownMenu.Item disabled={!s.episodes.some((e) => e.fileId)} onclick={() => ((langSeason = s.number), (langOpen = true))}>Select by codec or language…</DropdownMenu.Item>
								<DropdownMenu.Item class="text-danger-fg" disabled={!s.episodes.some((e) => e.fileId)}
									onclick={() => askDelete(`Delete the files of ${s.number === 0 ? 'Specials' : 'season ' + s.number}?`, s.episodes, s.number)}>Delete season files…</DropdownMenu.Item>
							</DropdownMenu.Content>
						</DropdownMenu.Root>
					</div>
				{/if}
			</div>
			{#if open || built.has(s.number)}
			<Table.Root class="[&_tbody_tr:last-child]:border-b-0 {open ? '' : 'hidden'}">
				<Table.Body>
					{#each [...s.episodes].reverse() as e (e.id)}
						{@const f = e.fileId ? files.get(e.fileId) : undefined}
						<!-- the air date matters only before it airs; aired ones keep it in the tooltip -->
						{@const airs = date(e.airDateUtc || e.airDate)}
						<Table.Row>
							<!-- selecting swaps the monitor switch for a checkbox as wide as it; the table drops the end
							     padding of cells holding a checkbox, so keep it here: the columns stay put -->
							<!-- viewers get neither the switch nor the action column: no empty cells -->
							{#if isAdmin()}
							<Table.Cell class="w-10 [&:has([role=checkbox])]:pe-4">
								{#if selecting}
									<div class="flex w-9 justify-center"><Checkbox checked={picked.includes(e.id)} aria-label="Select episode" onCheckedChange={(on) => pick(e.id, on)} /></div>
								{:else}
									<Switch size="sm" checked={e.monitored} aria-label="Monitor episode" disabled={!it.monitored} title={it.monitored ? undefined : 'The series is not monitored'}
										onCheckedChange={(v) => act(() => api('PUT', `/episodes/${e.id}`, { monitored: v }).then(reload))} />
								{/if}
							</Table.Cell>
							{/if}
							<Table.Cell class="w-16 tabular-nums text-fg-muted" title={e.scene ? 'scene ' + e.scene : ''}>
								{e.number}{e.absolute && it.seriesType === 'anime' ? ` (${e.absolute})` : ''}
							</Table.Cell>
							<Table.Cell class={e.monitored ? '' : 'text-fg-muted'}>
								{e.title || 'TBA'}
								{#if f}<div><Langs file={f} /></div>{/if}
							</Table.Cell>
							<Table.Cell class="w-36">
								<!-- the line under a badge is centred on it; a download in the queue takes the cell while it runs -->
								{@const q = downloadOf(e.id)}
								{#if q}<div class="w-36" title="{q.title} · {status(q).label}{f ? ' · replaces ' + f.quality : ''}"><DownloadProgress entry={q} labelled /></div>
								{:else if f}<div class="inline-flex flex-col items-center"><Badge title="{f.path} · aired {airs}">{f.quality}{f.version > 1 ? ' v' + f.version : ''}</Badge><span class="whitespace-nowrap"><FileInfo file={f} /></span></div>
								{:else if aired(e) && searchingFor(e)}<Badge variant="muted" class="gap-1" title="aired {airs}"><Spinner class="size-3" /> Searching</Badge>
								{:else if aired(e)}<Badge variant={e.monitored ? 'warning' : 'muted'} title="aired {airs}">Missing</Badge>
								{:else}<div class="inline-flex flex-col items-center"><Badge variant="muted">Unaired</Badge><span class="text-xs text-fg-muted">{e.airDateUtc || e.airDate ? airs : 'TBA'}</span></div>{/if}
							</Table.Cell>
							{#if isAdmin()}
							<Table.Cell class="w-28 text-right whitespace-nowrap">
									{#if searching()}
									<Button size="icon-xs" variant="ghost" aria-label="Search" title="Search" onclick={() => search({ itemId: id, episodeId: e.id })}><IconSearch /></Button>
									<Button size="icon-xs" variant="ghost" aria-label="Interactive search" title="Interactive search"
										onclick={() => showInteractive({ itemId: id, episodeId: e.id })}><IconUser /></Button>
									{/if}
									{#if f}
										<DropdownMenu.Root>
											<DropdownMenu.Trigger>
												{#snippet child({ props })}<Button {...props} size="icon-xs" variant="ghost" aria-label="File"><IconMenu /></Button>{/snippet}
											</DropdownMenu.Trigger>
											<DropdownMenu.Content align="end" class="max-w-80">
												<DropdownMenu.Label class="truncate font-mono text-mono-s font-normal text-fg-muted" title={f.path}>{basename(f.path)}</DropdownMenu.Label>
												<DropdownMenu.Item onclick={() => (reassigning = f)}>Reassign file…</DropdownMenu.Item>
												{#if searching()}<DropdownMenu.Item onclick={() => ((failingFile = f), (failConfirm = true))}>Mark as failed…</DropdownMenu.Item>{/if}
												<DropdownMenu.Item class="text-danger-fg" onclick={() => ((deletingFile = f), (fileConfirm = true))}>Delete file…</DropdownMenu.Item>
											</DropdownMenu.Content>
										</DropdownMenu.Root>
									{:else}
										<Button size="icon-xs" variant="ghost" aria-label="File" disabled><IconMenu /></Button>
									{/if}
							</Table.Cell>
							{/if}
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
			{/if}
		</section>
	{/each}

	<!-- Series files are handled on their episodes; only files linked to none are listed here. -->
	{@const listed = it.kind === 'movie' ? it.files : it.files.filter((f) => !f.episodeIds?.length)}
	{#if it.kind === 'movie' || listed.length}
	<section class="mt-8">
		<h2 class="mb-2 text-heading font-semibold">{it.kind === 'movie' ? 'File' : 'Files without episodes'}</h2>
		<Table.Root>
			<Table.Body>
				{#if it.kind === 'movie'}
					{#each queue as q (q.id)}
						<Table.Row>
							<Table.Cell class="w-full max-w-0"><div class="truncate font-mono text-mono-s" title={q.title}>{q.title}</div>
								<span class="text-caption text-fg-muted">{q.client}{q.indexer ? ' · ' + q.indexer : ''}</span></Table.Cell>
							<Table.Cell><Badge variant={status(q).tone}>{status(q).label}</Badge></Table.Cell>
							<Table.Cell colspan={2} class="w-48 max-w-48" title={amounts(q)}><DownloadProgress entry={q} /></Table.Cell>
						</Table.Row>
					{/each}
				{/if}
				{#each listed as f (f.id)}
					<Table.Row>
						<Table.Cell class="w-full max-w-0"><div class="truncate font-mono text-mono-s" title={f.path}>{basename(f.path)}</div><Langs file={f} /></Table.Cell>
						<Table.Cell><div class="inline-flex flex-col items-center"><Badge>{f.quality}</Badge><span class="whitespace-nowrap"><FileInfo file={f} /></span></div></Table.Cell>
						<Table.Cell class="text-fg-muted">{f.group ?? ''}</Table.Cell>
						<Table.Cell class="text-right whitespace-nowrap">
							{#if isAdmin()}
								<Button size="sm" variant="ghost" onclick={() => (reassigning = f)}>Reassign</Button>
								{#if searching()}<Button size="sm" variant="ghost" onclick={() => ((failingFile = f), (failConfirm = true))}>Mark as failed</Button>{/if}
								<Button size="sm" variant="ghost" class="text-danger-fg" onclick={() => ((deletingFile = f), (fileConfirm = true))}>Delete</Button>
							{/if}
						</Table.Cell>
					</Table.Row>
				{:else}
					{#if !queue.length}<Table.Row><Table.Cell class="py-6 text-center text-fg-muted">
						{#if searchTargets.length}<span class="inline-flex items-center gap-1.5"><Spinner class="size-3.5" /> Searching…</span>{:else}No file yet.{/if}
					</Table.Cell></Table.Row>{/if}
				{/each}
			</Table.Body>
		</Table.Root>
	</section>
	{/if}

	<Dialog.Root bind:open={historyOpen}>
		<Dialog.Content class="max-w-5xl">
			<Dialog.Header><Dialog.Title>History of {it.title}</Dialog.Title></Dialog.Header>
			<!-- the list scrolls inside the dialog; it loads when opened -->
			<div class="max-h-[70vh] overflow-y-auto">
				{#if historyOpen}{#key historyKey}<History query="&item={id}" />{/key}{/if}
			</div>
		</Dialog.Content>
	</Dialog.Root>

	<ReassignDialog bind:file={reassigning} item={it} ondone={reload} />

	<Confirm bind:open={deleting} title="Delete {it.title}?" action="Delete" destructive onconfirm={remove}>
		<Label class="mt-2 flex items-center gap-2"><Checkbox bind:checked={deleteFiles} /> Also delete the folder {it.path}</Label>
	</Confirm>
	<Confirm bind:open={fileConfirm} title="Delete file?" action="Delete" destructive
		onconfirm={() => act(() => api('DELETE', `/files/${deletingFile!.id}`).then(reload), 'File deleted')}>
		<span class="break-all">{deletingFile?.path} is deleted from disk.</span>
	</Confirm>

	<Confirm bind:open={bulkConfirm} title={bulk?.title ?? ''} action="Delete" destructive onconfirm={deleteBulk}>
		<span>{bulk?.fileIds.length} file{bulk?.fileIds.length === 1 ? '' : 's'} ({size(bulkSize)}) {bulk?.fileIds.length === 1 ? 'is' : 'are'} deleted from disk.</span>
		<Label class="mt-3 flex items-center gap-2"><Checkbox bind:checked={unmonitor} />
			Unmonitor {bulk?.season !== undefined ? 'the season' : 'the episodes'} so {bulk?.season !== undefined ? 'it is' : 'they are'} not downloaded again</Label>
	</Confirm>

	{@const langEps = it.seasons?.find((s) => s.number === langSeason)?.episodes}
	{#if langEps}
		<LangPick bind:open={langOpen} title="Select {langSeason === 0 ? 'specials' : 'season ' + langSeason} episodes by codec or language"
			episodes={langEps} {files} {picked} onpick={(ids) => ((selecting = true), (picked = [...new Set([...picked, ...ids])]))} />
	{/if}
	{#if selecting}
		<div use:portal class="pointer-events-none fixed inset-x-0 bottom-4 z-40 flex justify-center px-4">
			<div class="pointer-events-auto flex items-center gap-2 rounded-lg border border-border bg-surface-raised px-3 py-2 shadow-lg">
				{#if picked.length}
					<span class="text-control">{picked.length} episode{picked.length === 1 ? '' : 's'} selected</span>
					{#if pickedWithFiles.length}<span class="text-caption text-fg-muted">{size(fileIdsOf(pickedEpisodes).reduce((n, f) => n + (files.get(f)?.size ?? 0), 0))}</span>{/if}
				{:else}
					<span class="text-control text-fg-muted">Pick episodes</span>
				{/if}
				{#if searching()}<Button size="icon-sm" variant="ghost" aria-label="Search picked episodes" title="Search picked episodes" disabled={!picked.length}
					onclick={() => search({ itemId: id, episodeIds: pickedEpisodes.map((e) => e.id) })}><IconSearch /></Button>{/if}
				{#if isAdmin() && searching()}<Button size="sm" variant="ghost" class="text-danger-fg" disabled={!pickedWithFiles.length}
					onclick={() => (failManyConfirm = true)}>Mark as failed…</Button>{/if}
				<Button size="sm" variant="ghost" class="text-danger-fg" disabled={!pickedWithFiles.length}
					onclick={() => askDelete(`Delete the files of ${pickedWithFiles.length} episode${pickedWithFiles.length === 1 ? '' : 's'}?`, pickedWithFiles)}>Delete files…</Button>
				{#if picked.length}<Button size="sm" variant="ghost" onclick={() => (picked = [])}>Clear</Button>{/if}
				<Button size="icon-sm" variant="ghost" aria-label="Stop selecting" title="Stop selecting" onclick={() => ((selecting = false), (picked = []))}><IconClose /></Button>
			</div>
		</div>
	{/if}

	{@const failCount = fileIdsOf(pickedWithFiles).length}
	<Confirm bind:open={failManyConfirm} title="Mark {failCount} file{failCount === 1 ? '' : 's'} as failed?" action="Mark as failed" destructive onconfirm={failPicked}>
		The files of {pickedWithFiles.length} episode{pickedWithFiles.length === 1 ? '' : 's'} are deleted from disk, their releases are blocklisted for this series, and one search
		starts for all of them.
	</Confirm>

	<Confirm bind:open={failConfirm} title="Mark release as failed?" action="Mark as failed" destructive
		onconfirm={() => act(() => api('POST', `/files/${failingFile!.id}/fail`).then(() => (reload(), pollActivity(true))), 'Marked as failed; searching again')}>
		<span class="break-all">{basename(failingFile?.path ?? '')} is deleted from disk, its release is blocklisted for this {it.kind === 'movie' ? 'movie' : 'series'}, and a new search starts.</span>
	</Confirm>

	<Dialog.Root open={renames !== null} onOpenChange={(o) => !o && (renames = null)}>
		<Dialog.Content class="max-w-3xl">
			<Dialog.Header><Dialog.Title>Rename</Dialog.Title></Dialog.Header>
			{#if renames?.length}
				<div class="max-h-96 space-y-3 overflow-y-auto">
					{#each renames as r (r.fileId)}
						<Label class="flex items-start gap-3">
							<Checkbox checked={renameSel.includes(r.fileId)}
								onCheckedChange={(c) => (renameSel = c ? [...renameSel, r.fileId] : renameSel.filter((x) => x !== r.fileId))} />
							<div class="font-mono text-mono-s break-all">
								{#if r.fileId === 0}<div class="font-sans text-caption text-fg-muted">Folder</div>{/if}
								<div class="text-fg-muted line-through">{r.from}</div>
								<div>{r.to}</div>
							</div>
						</Label>
					{/each}
				</div>
				<Dialog.Footer><Button onclick={rename} disabled={!renameSel.length}>Rename {renameSel.length}</Button></Dialog.Footer>
			{:else}
				<p class="text-fg-muted">The folder and all files already match the naming templates.</p>
			{/if}
		</Dialog.Content>
	</Dialog.Root>

	<Dialog.Root bind:open={reidentifying}>
		<Dialog.Content class="max-w-2xl sm:top-[8vh] sm:translate-y-0" onOpenAutoFocus={focusInput}>
			<Dialog.Header>
				<Dialog.Title>Re-identify</Dialog.Title>
				<Dialog.Description>
					Point {it.title} at another {onTVDB ? 'TheTVDB' : 'TMDB'} entry. Metadata is refreshed; files stay.
				</Dialog.Description>
			</Dialog.Header>
			<MediaSearch kind={it.kind} anime={kindOf(it) === 'anime'} bind:term={reTerm} provider={onTVDB ? 'tvdb' : 'tmdb'}
				mark={(f) => (idOf(f) === idOf(it) ? 'current' : '')}
				onpick={async (f) => {
					newID = String(idOf(f));
					rePicked = `${f.title} ${f.year ?? ''}`;
					await tick();
					reButton?.focus();
				}} />
			<div class="flex items-center gap-2">
				<Label class="shrink-0">{onTVDB ? 'TVDB' : 'TMDB'} id</Label>
				<Input bind:value={newID} inputmode="numeric" class="w-32" oninput={() => (rePicked = '')} />
				<span class="truncate text-caption text-fg-muted">{rePicked}</span>
			</div>
			<Dialog.Footer>
				<Button bind:ref={reButton} onclick={reidentify} disabled={!Number(newID) || Number(newID) === idOf(it)}>Re-identify</Button>
			</Dialog.Footer>
		</Dialog.Content>
	</Dialog.Root>
{:else if cached}
	{@const lib = libraries.find((l) => l.kind === kindOf(cached))!}
	<a href={lib.href} class="mb-4 inline-block text-caption text-fg-muted hover:text-fg">← {lib.label}</a>
	<div class="flex flex-col gap-6 sm:flex-row">
		<Poster src={cached.meta.poster} title={cached.title} class="w-40 shrink-0 self-start shadow-sm" />
		<div class="min-w-0 flex-1">
			<h1 class="text-display-s font-semibold tracking-tight">{cached.title} <span class="text-fg-muted">{cached.year ?? ''}</span></h1>
			<p class="mt-2 text-fg-muted">Loading…</p>
		</div>
	</div>
{/if}

{#if item && item.kind === 'series'}
	<SourceDialog bind:open={sourcing} {item} preselect={sourceGroup} onchanged={() => (reload(), invalidateItems())} />
	<Dialog.Root bind:open={moving}>
		<Dialog.Content class="max-w-md">
			<Dialog.Header>
				<Dialog.Title>Move to library</Dialog.Title>
				<Dialog.Description>
					The folder moves to the {moveTo === 'anime' ? 'anime' : 'series'} root folder. Files are renamed in place on the same
					filesystem, so hardlinks stay intact.
				</Dialog.Description>
			</Dialog.Header>
			<div class="grid gap-4">
				<p class="text-body">
					{kindOf(item) === 'anime' ? 'Anime' : 'Series'} → <span class="font-medium">{moveTo === 'anime' ? 'Anime' : 'Series'}</span>
				</p>
				{#if moveTo === 'series'}
					<div class="grid gap-1.5">
						<Label>Type</Label>
						<Select.Root type="single" bind:value={moveType}>
							<Select.Trigger>{moveType}</Select.Trigger>
							<Select.Content>
								<Select.Item value="standard">standard</Select.Item>
								<Select.Item value="daily">daily</Select.Item>
							</Select.Content>
						</Select.Root>
					</div>
				{/if}
				<div class="grid gap-1.5">
					<Label>Profile</Label>
					<Select.Root type="single" bind:value={moveProfile} disabled={profiles(moveTo).length < 2}>
						<Select.Trigger>{moveProfile}</Select.Trigger>
						<Select.Content>{#each profiles(moveTo) as p (p)}<Select.Item value={p}>{p}</Select.Item>{/each}</Select.Content>
					</Select.Root>
				</div>
			</div>
			<Dialog.Footer>
				<Button variant="ghost" onclick={() => (moving = false)}>Cancel</Button>
				<Button onclick={move}>Move to {moveTo === 'anime' ? 'Anime' : 'Series'}</Button>
			</Dialog.Footer>
		</Dialog.Content>
	</Dialog.Root>
{/if}
