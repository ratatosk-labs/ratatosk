<script lang="ts" module>
	// The library pages (all, series, anime, movies) share their filter, so the tabs switch pages
	// like a filter would.
	const shared = $state({ filter: '', show: 'all' });
</script>

<script lang="ts">
	import * as Select from '@pocket-id/ui/select';
	import * as Table from '@pocket-id/ui/table';
	import { Button } from '@pocket-id/ui/button';
	import { Input } from '@pocket-id/ui/input';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { Badge } from '@pocket-id/ui/badge';
	import { Skeleton } from '@pocket-id/ui/skeleton';
	import { api, act, undoable, size, kindOf, libraries, type Item, type Kind } from '$lib/api';
	import { isAdmin, librariesOn, searching } from '$lib/session.svelte';
	import { loadConfig, profiles } from '$lib/config.svelte';
	import { ui, pollActivity, watchTask, type Task } from '$lib/ui.svelte';
	import { invalidateItems, itemList, itemsLoaded } from '$lib/items.svelte';
	import Poster from './Poster.svelte';
	import Confirm from './Confirm.svelte';
	import { portal } from '$lib/portal';
	import { toast } from 'svelte-sonner';
	import { Label } from '@pocket-id/ui/label';
	import IconAdd from '~icons/solar/add-circle-linear';
	import IconGrid from '~icons/solar/widget-4-linear';
	import IconList from '~icons/solar/list-linear';
	import IconRefresh from '~icons/solar/refresh-linear';
	import IconUp from '~icons/solar/alt-arrow-up-linear';
	import IconDown from '~icons/solar/alt-arrow-down-linear';

	// kind 'all' is the main library: every kind, each card and row says which
	let { kind }: { kind: Kind | 'all' } = $props();
	const all = $derived(kind === 'all');
	const lib = $derived(libraries.find((l) => l.kind === kind) ?? { kind: 'all', href: '/', label: 'Library', one: 'item' });
	const many = $derived(all ? "items" : lib.label.toLowerCase());
	const kindLabel = (i: Item) => libraries.find((l) => l.kind === kindOf(i))!.one;

	type SortKey = 'title' | 'year' | 'profile' | 'files' | 'size' | 'added';
	const sortLabels: Record<SortKey, string> = { title: 'Title', year: 'Year', profile: 'Profile', files: 'Files', size: 'Size', added: 'Added' };

	// the shared list shows at once on a revisit (no skeletons, posters stay); it is refreshed behind it
	const items = $derived(itemsLoaded() ? itemList().filter((i) => all || kindOf(i) === kind) : null);
	let view = $state<'grid' | 'list'>((localStorage.getItem('view') as 'grid' | 'list') ?? 'grid');
	let sort = $state<SortKey>((localStorage.getItem('sort') as SortKey) ?? 'title');
	let desc = $state(localStorage.getItem('desc') === '1');
	let selected = $state<number[]>([]);
	let bulkProfile = $state('');
	let deleting = $state(false);
	let renaming = $state(false);
	let deleteFiles = $state(false);

	const load = invalidateItems;
	$effect(() => {
		kind;
		selected = [];
		load();
		loadConfig();
	});
	$effect(() => {
		localStorage.setItem('view', view);
		localStorage.setItem('sort', sort);
		localStorage.setItem('desc', desc ? '1' : '');
	});

	const missing = (i: Item) => (i.kind === 'movie' ? !i.hasFile : i.episodesWithFile < i.episodes);
	const files = (i: Item) => (i.kind === 'movie' ? (i.hasFile ? 1 : 0) : i.episodesWithFile / Math.max(i.episodes, 1));
	const cmp: Record<SortKey, (a: Item, b: Item) => number> = {
		title: (a, b) => a.sortTitle.localeCompare(b.sortTitle),
		year: (a, b) => (a.year ?? 0) - (b.year ?? 0),
		profile: (a, b) => a.profile.localeCompare(b.profile),
		files: (a, b) => files(a) - files(b) || a.episodesWithFile - b.episodesWithFile,
		size: (a, b) => a.size - b.size,
		added: (a, b) => a.addedAt.localeCompare(b.addedAt)
	};
	const shown = $derived(
		(items ?? [])
			.filter((i) => shared.show === 'all' || (shared.show === 'missing' ? i.monitored && missing(i) : shared.show === 'unmonitored' ? !i.monitored : i.monitored))
			.filter((i) => i.title.toLowerCase().includes(shared.filter.toLowerCase()))
			.sort((a, b) => (desc ? -1 : 1) * (cmp[sort](a, b) || cmp.title(a, b)))
	);
	function sortBy(k: SortKey) {
		if (sort === k) desc = !desc;
		else [sort, desc] = [k, k === 'size' || k === 'added'];
	}

	function progress(i: Item) {
		if (i.kind === 'movie') return i.hasFile ? 'Downloaded' : i.monitored ? 'Missing' : 'Unmonitored';
		return `${i.episodesWithFile}/${i.episodes}`;
	}
	const dot = { success: 'bg-success-solid', warning: 'bg-warning-solid', muted: 'bg-fg-subtle' };
	const tone = (i: Item) => (!i.monitored ? 'muted' : missing(i) ? 'warning' : 'success');

	// an item deleted meanwhile (here or elsewhere) leaves the selection, so a bulk action never names it
	$effect(() => {
		if (!items) return;
		const kept = selected.filter((id) => items.some((i) => i.id === id));
		if (kept.length !== selected.length) selected = kept;
	});

	async function bulk(body: Record<string, unknown>, done: string) {
		const ids = selected;
		if (body.delete) {
			// a task: folders on a share take seconds each; the list drops each item as it goes
			const r = await api<{ task: Task }>('POST', '/items/bulk', { ids, ...body }).catch(() => null);
			if (r) {
				selected = [];
				toast.info(r.task.label + ' started');
				watchTask(r.task);
			}
			return;
		}
		const run = () => api('POST', '/items/bulk', { ids, ...body });
		// monitoring and profile changes can be undone: each item gets its own value back
		const key = 'monitored' in body ? 'monitored' : 'profile' in body ? 'profile' : null;
		const before = (items ?? []).filter((i) => ids.includes(i.id)).map((i) => [i.id, key ? i[key] : null] as const);
		const undo = async () => {
			const groups = new Map<unknown, number[]>();
			for (const [i, v] of before) groups.set(v, [...(groups.get(v) ?? []), i]);
			for (const [v, group] of groups) await api('POST', '/items/bulk', { ids: group, [key!]: v });
			load();
		};
		if (await (key ? undoable(run, done, undo) : act(run, done))) {
			selected = [];
			load();
			if (body.search || body.rename) pollActivity(true);
		}
	}
	// profiles differ by kind: they are set only for a selection of one kind
	const selectedKind = $derived.by(() => {
		const kinds = new Set((items ?? []).filter((i) => selected.includes(i.id)).map(kindOf));
		return kinds.size === 1 ? [...kinds][0] : null;
	});
	const toggle = (id: number) => (selected = selected.includes(id) ? selected.filter((x) => x !== id) : [...selected, id]);
</script>

{#snippet add()}
	{#if all}
		<Button onclick={() => (ui.add = 'any')}><IconAdd /> Add</Button>
	{:else}
		<!-- one label on every library page, so the header keeps its layout -->
		<Button onclick={() => (ui.add = kind as Kind)}><IconAdd /> Add</Button>
	{/if}
{/snippet}

<!-- a movie: a dot, and its number of files when there are several versions; a series: episodes -->
{#snippet status(i: Item)}
	{#if i.kind === 'movie'}
		<span class="flex items-center gap-1.5 tabular-nums" title={progress(i)}>
			<span class="size-1.5 rounded-full {dot[tone(i)]}"></span>{#if i.fileCount > 1}{i.fileCount}{/if}
		</span>
	{:else}
		<Badge variant={tone(i)}>{progress(i)}</Badge>
	{/if}
{/snippet}

{#snippet head(k: SortKey, cls = '')}
	<Table.Head class={cls}>
		<button class="inline-flex items-center gap-1 hover:text-fg" onclick={() => sortBy(k)}>
			{sortLabels[k]}
			{#if sort === k}{#if desc}<IconDown class="size-3" />{:else}<IconUp class="size-3" />{/if}{/if}
		</button>
	</Table.Head>
{/snippet}

<div class="flex flex-wrap items-center gap-2">
	<div class="mr-auto">
		<h1 class="text-display-s font-semibold tracking-tight">{lib.label}</h1>
		<!-- count and size of what is shown: this tab, after the filter -->
		<p class="text-fg-muted">
			{#if items}
				{shown.length === items.length ? `${items.length} in library` : `${shown.length} of ${items.length} shown`}<span class="mx-1.5 text-fg-subtle">·</span>{size(shown.reduce((n, i) => n + i.size, 0))}
			{:else}&nbsp;{/if}
		</p>
	</div>
	<Input bind:value={shared.filter} placeholder="Filter" class="w-44" />
	<Select.Root type="single" bind:value={shared.show}>
		<Select.Trigger class="w-36">{{ all: 'All', monitored: 'Monitored', missing: 'Missing', unmonitored: 'Unmonitored' }[shared.show]}</Select.Trigger>
		<Select.Content>
			<Select.Item value="all">All</Select.Item>
			<Select.Item value="monitored">Monitored</Select.Item>
			<Select.Item value="missing">Missing</Select.Item>
			<Select.Item value="unmonitored">Unmonitored</Select.Item>
		</Select.Content>
	</Select.Root>
	{#if view === 'grid'}
		<Select.Root type="single" value={sort} onValueChange={(v) => sortBy(v as SortKey)}>
			<Select.Trigger class="w-32">{sortLabels[sort]} {desc ? '↓' : '↑'}</Select.Trigger>
			<Select.Content>
				{#each Object.entries(sortLabels) as [k, l] (k)}<Select.Item value={k}>{l}</Select.Item>{/each}
			</Select.Content>
		</Select.Root>
	{/if}
	<Button variant="ghost" size="icon" aria-label="Toggle view" onclick={() => (view = view === 'grid' ? 'list' : 'grid')}>
		{#if view === 'grid'}<IconList />{:else}<IconGrid />{/if}
	</Button>
	{#if isAdmin()}
		<Button variant="secondary" onclick={() => act(() => api<{ task: Task }>('POST', '/library/rescan').then((r) => watchTask(r.task)), 'Library rescan started')}>
			<IconRefresh /> Rescan
		</Button>
		{@render add()}
	{/if}
</div>

<!-- the same pages as the sidebar's Library entries -->
<nav class="mt-4 flex gap-1" aria-label="Library kinds">
	{#each [{ kind: 'all', href: '/', label: 'All' }, ...librariesOn()] as l (l.kind)}
		<a href={l.href} data-sveltekit-noscroll data-sveltekit-keepfocus
			class="rounded-xs px-2.5 py-1 text-control transition-colors {l.kind === kind ? 'bg-fg/10 text-fg' : 'text-fg-muted hover:text-fg'}">{l.label}</a>
	{/each}
</nav>

<!-- Esc clears the selection, unless a dialog or menu is open (Esc closes that first) -->
<svelte:window
	onkeydown={(ev) => {
		if (ev.key === 'Escape' && selected.length && !ev.defaultPrevented && !document.querySelector('[role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]'))
			selected = [];
	}}
/>

{#if isAdmin() && selected.length > 0}
	<div use:portal class="pointer-events-none fixed inset-x-0 bottom-4 z-40 flex justify-center px-4">
	<div class="pointer-events-auto flex flex-wrap items-center gap-2 rounded-lg border border-border bg-surface-raised px-3 py-2 shadow-lg">
		<span class="px-2 text-control">{selected.length} selected</span>
		<Button size="sm" variant="secondary" onclick={() => bulk({ monitored: true }, 'Monitored')}>Monitor</Button>
		<Button size="sm" variant="secondary" onclick={() => bulk({ monitored: false }, 'Unmonitored')}>Unmonitor</Button>
		{#if searching()}<Button size="sm" variant="secondary" onclick={() => bulk({ search: true }, 'Searches started')}>Search</Button>{/if}
		<Button size="sm" variant="secondary" onclick={() => (renaming = true)}>Rename files…</Button>
		<!-- also with one profile when a selected item has one no longer in the config (renamed) -->
		{#if selectedKind && (profiles(selectedKind).length > 1 || (items ?? []).some((i) => selected.includes(i.id) && !profiles(selectedKind).includes(i.profile)))}
			<Select.Root type="single" bind:value={bulkProfile} onValueChange={(p) => bulk({ profile: p }, 'Profile set to ' + p)}>
			<Select.Trigger size="sm" class="w-40">Set profile…</Select.Trigger>
			<Select.Content>
				{#each profiles(selectedKind) as p (p)}<Select.Item value={p}>{p}</Select.Item>{/each}
			</Select.Content>
		</Select.Root>
		{/if}
		<Button size="sm" variant="ghost" class="text-danger-fg" onclick={() => ((deleteFiles = false), (deleting = true))}>Delete…</Button>
		<Button size="sm" variant="ghost" onclick={() => (selected = [])}>Clear</Button>
	</div>
	</div>
{/if}

<div class="mt-6">
	{#if !items}
		<div class="grid grid-cols-3 gap-4 sm:grid-cols-5 lg:grid-cols-7">
			{#each Array(14) as _, i (i)}<Skeleton class="aspect-[2/3]" />{/each}
		</div>
	{:else if shown.length === 0}
		<div class="py-16 text-center text-fg-muted">
			{items.length ? 'Nothing matches.' : all ? "Nothing in the library yet." : `No ${many} yet.`}
			{#if !items.length && isAdmin()}<div class="mt-4">{@render add()}</div>{/if}
		</div>
	{:else if view === 'grid'}
		<div class="grid grid-cols-3 gap-x-4 gap-y-6 sm:grid-cols-5 lg:grid-cols-7">
			{#each shown as i (i.id)}
				<a href="/item/{i.id}" class="group relative">
					<Poster src={i.meta.poster} title={i.title} class="transition-transform group-hover:-translate-y-0.5 {i.monitored ? '' : 'opacity-60'}" />
					{#if isAdmin()}
						<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
						<div
							class="absolute top-1.5 left-1.5 rounded-xs bg-surface/80 p-1 {selected.includes(i.id) ? '' : 'opacity-0 group-hover:opacity-100'}"
							onclick={(e) => (e.preventDefault(), toggle(i.id))}
						>
							<Checkbox checked={selected.includes(i.id)} aria-label="Select {i.title}" />
						</div>
					{/if}
					<div class="mt-2 truncate text-control font-medium">{i.title}</div>
					<div class="flex items-center justify-between text-caption text-fg-muted">
						<span>{i.year ?? ''}</span>
						{@render status(i)}
					</div>
				</a>
			{/each}
		</div>
	{:else}
		<Table.Root>
			<Table.Header>
				<Table.Row>
					{#if isAdmin()}
						<Table.Head class="w-8">
							<Checkbox checked={selected.length === shown.length} aria-label="Select all"
								onCheckedChange={(c) => (selected = c ? shown.map((i) => i.id) : [])} />
						</Table.Head>
					{/if}
					{@render head('title')}
					{#if all}<Table.Head>Kind</Table.Head>{/if}
					{@render head('profile')}
					{@render head('files')}
					{@render head('size', 'text-right')}
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each shown as i (i.id)}
					<Table.Row>
						{#if isAdmin()}
							<Table.Cell><Checkbox checked={selected.includes(i.id)} onCheckedChange={() => toggle(i.id)} aria-label="Select {i.title}" /></Table.Cell>
						{/if}
						<Table.Cell>
							<a href="/item/{i.id}" class="font-medium hover:underline {i.monitored ? '' : 'text-fg-muted'}">{i.title}</a>
							{#if i.seriesType === 'daily'}<Badge variant="outline" class="ml-1">daily</Badge>{/if}
						</Table.Cell>
						{#if all}<Table.Cell class="text-fg-muted capitalize">{kindLabel(i)}</Table.Cell>{/if}
						<Table.Cell class="text-fg-muted">{i.profile}</Table.Cell>
						<Table.Cell>{@render status(i)}</Table.Cell>
						<Table.Cell class="text-right text-fg-muted tabular-nums">{size(i.size)}</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
	{/if}
</div>

<Confirm bind:open={renaming} title="Rename the files of {selected.length} {selected.length === 1 ? lib.one : many}?" action="Rename"
	onconfirm={() => bulk({ rename: true }, 'Renaming started')}>
	Files are renamed to the naming formats, as "Rename files…" on an item does. It runs as one task; its result shows in the activity list.
</Confirm>
<Confirm bind:open={deleting} title="Delete {selected.length} {selected.length === 1 ? lib.one : many}?" action="Delete" destructive
	onconfirm={() => bulk({ delete: true, deleteFiles }, `Deleted ${selected.length}`)}>
	<span class="block max-h-40 overflow-y-auto">{(items ?? []).filter((i) => selected.includes(i.id)).map((i) => i.title).join(', ')}</span>
	<Label class="mt-3 flex items-center gap-2"><Checkbox bind:checked={deleteFiles} /> Also delete their folders and files</Label>
</Confirm>
