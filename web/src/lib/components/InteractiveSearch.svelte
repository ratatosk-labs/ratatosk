<script lang="ts">
	import { untrack } from 'svelte';
	import * as Dialog from '@pocket-id/ui/dialog';
	import { Button } from '@pocket-id/ui/button';
	import { Badge } from '@pocket-id/ui/badge';
	import { Spinner } from '@pocket-id/ui/spinner';
	import { Switch } from '@pocket-id/ui/switch';
	import { Label } from '@pocket-id/ui/label';
	import { Input } from '@pocket-id/ui/input';
	import { api, act, ago, size, type Release } from '$lib/api';
	import { searches, interactive, dismiss, update, light, progress, ask, type OnDemand, type Search } from '$lib/searches.svelte';
	import IconDownload from '~icons/solar/download-minimalistic-linear';
	import IconDanger from '~icons/solar/danger-triangle-linear';
	import IconUp from '~icons/solar/alt-arrow-up-linear';
	import IconDown from '~icons/solar/alt-arrow-down-linear';
	import IconMinimize from '~icons/solar/minimize-square-minimalistic-linear';
	import IconClose from '~icons/solar/close-circle-linear';
	import IconRefresh from '~icons/solar/refresh-linear';
	import IconSearch from '~icons/solar/magnifer-linear';

	type Key = 'rank' | 'score' | 'quality' | 'size' | 'age';
	let sort = $state<Key>('score');
	let desc = $state(true);
	const step = 250;
	let limit = $state(step); // rows loaded; scrolling near the end loads more
	let loading = $state(false);
	let scroller = $state<HTMLElement>();
	// Filters, applied on the server. Hiding rejected releases is remembered; the rest is per search.
	let packsOnly = $state(false); // season searches: hide releases that are not season packs
	let hideRejected = $state(localStorage.getItem('ratatosk.hideRejected') === 'true');
	let typed = $state(''); // the filter box; query follows it after a pause
	let query = $state('');
	$effect(() => {
		const q = typed.trim();
		const t = setTimeout(() => untrack(() => q !== query && ((query = q), refilter())), 250);
		return () => clearTimeout(t);
	});
	const refilter = () => ((limit = step), scroller?.scrollTo({ top: 0 }));
	const narrowed = $derived(hideRejected || query !== '');
	const what = $derived((narrowed ? 'matching ' : '') + (packsOnly ? 'season packs' : 'releases'));

	// The open search: its first `limit` rows, sorted on the server, polled while it runs.
	// Closing the dialog only minimizes it to the dock.
	let current = $state<Search | null>(null);
	let polls = $state(0); // bumped to poll again after asking an onDemand indexer
	$effect(() => {
		const id = searches.open;
		if (id === null) return void (tip = null); // keep the content while the dialog animates out
		untrack(() => {
			if (current?.id !== id) [current, limit, packsOnly, typed, query] = [null, step, false, '', ''];
		});
		void polls;
		const path = `/search/interactive/${id}?sort=${sort}&desc=${desc}&limit=${limit}${packsOnly ? '&packs=true' : ''}${hideRejected ? '&rejected=false' : ''}${query ? '&q=' + encodeURIComponent(query) : ''}`;
		let timer: ReturnType<typeof setTimeout>;
		let live = true;
		const poll = async () => {
			try {
				const s = await api<Search>('GET', path, undefined, { quiet: true });
				if (!live) return;
				[current, loading] = [s, false];
				update(s);
				if (s.running) timer = setTimeout(poll, 400);
			} catch {
				if (live) searches.open = null; // gone (expired or stopped elsewhere)
			}
		};
		poll();
		return () => ((live = false), clearTimeout(timer));
	});

	const rows = $derived(current?.results ?? []);
	const rejected = (r: Release) => (r.rejections?.length ?? 0) > 0;
	function sortBy(k: Key) {
		if (sort === k) desc = !desc;
		else [sort, desc] = [k, k !== 'age'];
		scroller?.scrollTo({ top: 0 });
	}
	function scrolled(e: Event) {
		tip = null;
		const el = e.currentTarget as HTMLElement;
		if (!loading && current && rows.length < current.count && el.scrollTop + el.clientHeight > el.scrollHeight - 800)
			[loading, limit] = [true, rows.length + step];
	}

	// One shared tooltip: a component per row made the table slow to open and close.
	type Line = [string, string?];
	let tip = $state<{ x: number; y: number; lines: Line[] } | null>(null);
	const formatLines = (r: Release): Line[] =>
		r.formats?.length ? r.formats.map((f, i) => [f, String(r.formatScores?.[i] ?? 0)]) : [['No custom formats matched']];
	function tipOn(lines: Line[]) {
		const show = (e: Event) => {
			const b = (e.currentTarget as HTMLElement).getBoundingClientRect();
			tip = { x: b.left + b.width / 2, y: b.top, lines };
		};
		const hide = () => (tip = null);
		return { onmouseenter: show, onfocus: show, onmouseleave: hide, onblur: hide };
	}

	// What asking an onDemand indexer costs, from the search plan.
	const queries = (n: number) => n + (n === 1 ? ' query' : ' queries');
	const cost = (o: OnDemand) => (o.max === 0 ? '' : o.min === o.max ? queries(o.min) : `${o.min}–${queries(o.max)}`);
	const costNote = (o: OnDemand) =>
		[cost(o) && 'about ' + cost(o), o.left >= 0 && `${o.left} left`].filter(Boolean).join(', ');
	async function askIndexer(o: OnDemand) {
		if (current && (await act(() => ask(current!.id, o.name)))) polls++;
	}

	async function grab(r: Release) {
		if (await act(() => api('POST', '/search/grab', { key: r.key }), 'Grabbed ' + r.release.title, 'Grabbing…'))
			searches.grabbed = [...searches.grabbed, r.key];
	}
</script>

{#snippet head(k: Key, label: string, cls = '')}
	<th class="px-2 py-2 font-medium {cls}">
		<button class="inline-flex items-center gap-1 hover:text-fg" onclick={() => sortBy(k)}>
			{label}
			{#if sort === k}{#if desc}<IconDown class="size-3" />{:else}<IconUp class="size-3" />{/if}{/if}
		</button>
	</th>
{/snippet}

<Dialog.Root open={searches.open !== null} onOpenChange={(o) => !o && (searches.open = null)}>
	<Dialog.Content class="w-[min(96vw,1400px)] max-w-none overflow-hidden sm:top-[4vh] sm:translate-y-0" showCloseButton={false}>
		<Dialog.Header>
			<div class="flex items-start gap-3">
				<div class="min-w-0 flex-1">
					<Dialog.Title class="flex items-center gap-2">
						{#if current}<span class="size-2 shrink-0 rounded-full {light(current)}"></span>{/if}
						Interactive search{current ? ': ' + current.label : ''}
					</Dialog.Title>
					<Dialog.Description class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1">
						{#if !current}
							Starting…
						{:else if current.running}
							<span class="inline-flex items-center gap-1.5"><Spinner class="size-3.5" />
								{progress(current)}</span>
						{:else}
							<span>{current.count} {what}</span>
						{/if}
						{#if current?.cachedAt}<span>· some indexer answers are from {ago(current.cachedAt)}</span>{/if}
						{#if current?.errors?.length}<span class="text-danger-fg">· {current.errors.join('; ')}</span>{/if}
						{#if current?.skipped?.length}<span class="text-warning-fg">· left out: {current.skipped.join('; ')}</span>{/if}
					</Dialog.Description>
					{#if current?.onDemand?.some((o) => !o.asked)}
						<div class="mt-2 flex flex-wrap items-center gap-2">
							{#each current.onDemand.filter((o) => !o.asked) as o (o.name)}
								<Button size="sm" variant="outline" disabled={o.left === 0 || current.phase === 'preparing'}
									title={o.left === 0 ? `${o.title} has no queries left` : `Search ${o.title} too: it is asked only when you ask`}
									onclick={() => askIndexer(o)}><IconSearch /> Ask {o.title}
									{#if costNote(o)}<span class="text-fg-muted">· {costNote(o)}</span>{/if}</Button>
							{/each}
						</div>
					{/if}
				</div>
				{#if current && !current.running}
					<Button size="sm" variant="ghost" onclick={() => interactive(current!.target, true)}><IconRefresh /> Search again</Button>
				{/if}
				<Button size="icon-sm" variant="ghost" aria-label="Minimize" title="Minimize (esc)" onclick={() => (searches.open = null)}><IconMinimize /></Button>
				<Button size="icon-sm" variant="ghost" aria-label="Close" title={current?.running ? 'Stop and close' : 'Close'}
					onclick={() => searches.open !== null && dismiss(searches.open)}><IconClose /></Button>
			</div>
		</Dialog.Header>
		<div class="flex flex-wrap items-center gap-x-5 gap-y-2">
			<div class="relative w-80">
				<IconSearch class="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-fg-muted" />
				<Input class="pl-8" placeholder="Filter by title, group, indexer or quality" aria-label="Filter releases" bind:value={typed} />
			</div>
			<Label class="flex items-center gap-2 font-normal text-fg-muted"><Switch size="sm" bind:checked={hideRejected}
				onCheckedChange={(on) => (localStorage.setItem('ratatosk.hideRejected', String(on)), refilter())} /> Hide rejected</Label>
			{#if current?.target.season !== undefined}
				<Label class="flex items-center gap-2 font-normal text-fg-muted"><Switch size="sm" bind:checked={packsOnly} onCheckedChange={refilter} />
					Season packs only{current.packs ? ` (${current.packs})` : ''}</Label>
			{/if}
		</div>
		<div bind:this={scroller} class="-mx-6 h-[74vh] overflow-auto px-6" onscroll={scrolled}>
			{#if current?.failed}
				<p class="py-16 text-center text-danger-fg">{current.error || [...(current.errors ?? []), ...(current.skipped ?? [])].join('; ') || 'The search failed.'}</p>
			{:else if rows.length === 0}
				<div class="flex items-center justify-center gap-2 py-16 text-fg-muted">
					{#if !current || current.running}<Spinner /> {progress(current)}{:else}No {what} found.{/if}
				</div>
			{:else}
					<table class="w-full table-fixed text-control">
						<colgroup>
							<col />
							<col class="w-28" />
							<col class="w-20" />
							<col class="w-24" />
							<col class="w-36" />
							<col class="w-20" />
							<col class="w-16" />
							<col class="w-20" />
						</colgroup>
						<thead class="sticky top-0 z-10 bg-surface-raised text-left text-caption text-fg-muted">
							<tr class="border-b border-border">
								<th class="px-2 py-2 font-medium">Release</th>
								<th class="px-2 py-2 font-medium">Indexer</th>
								{@render head('age', 'Age')}
								{@render head('size', 'Size')}
								{@render head('quality', 'Quality')}
								{@render head('score', 'Score', 'text-right')}
								{@render head('rank', 'Rank', 'text-right')}
								<th></th>
							</tr>
						</thead>
						<tbody>
							{#each rows as r (r.key)}
								{@const bad = rejected(r)}
								{@const took = r.grabbed || searches.grabbed.includes(r.key)}
								<tr class="border-b border-border/60 {took ? 'bg-success-soft/40' : bad ? 'text-fg-muted' : ''}">
									<td class="truncate px-2 py-1.5" title={r.release.title}>
										<div class="flex items-center gap-2">
											{#if took}<Badge variant="success" class="shrink-0" title={r.grabbed ? 'Grabbed ' + new Date(r.grabbed).toLocaleString() : 'Grabbed'}>Grabbed{r.grabbed ? ' ' + ago(r.grabbed) : ''}</Badge>{/if}
											<span class="truncate font-medium">{r.release.title}</span>
										</div>
										<div class="truncate text-caption text-fg-subtle">
											{r.episodes?.join(', ') ?? ''}{r.languages?.length ? ' · ' + r.languages.join(', ') : ''}
										</div>
									</td>
									<td class="truncate px-2" title={r.indexers?.join(', ') ?? r.release.indexer}>{r.release.indexer}{#if r.indexers}<span class="text-fg-muted"> +{r.indexers.length - 1}</span>{/if}</td>
									<td class="truncate px-2">{ago(r.release.publishDate)}</td>
									<td class="truncate px-2 tabular-nums">{size(r.release.size)}</td>
									<td class="truncate px-2"><Badge>{r.quality ?? '?'}</Badge></td>
									<td class="px-2 text-right">
										<button class="tabular-nums underline decoration-dotted underline-offset-4" {...tipOn(formatLines(r))}>{r.score}</button>
									</td>
									<td class="px-2 text-right tabular-nums text-fg-muted">{r.rank + 1}</td>
									<td class="px-2 text-right whitespace-nowrap">
										{#if bad}
											<button class="mr-1 align-middle text-warning-fg" aria-label="Rejections"
												{...tipOn((r.rejections ?? []).map((x) => [x.message]))}><IconDanger /></button>
										{/if}
										<Button size="icon-sm" variant={bad ? 'ghost' : 'secondary'} aria-label="Grab"
											disabled={searches.grabbed.includes(r.key) || !r.itemId} onclick={() => grab(r)}><IconDownload /></Button>
									</td>
								</tr>
							{/each}
							{#if current && rows.length < current.count && !current.running}
								<tr><td colspan="8" class="py-3 text-center text-caption text-fg-muted">
									<span class="inline-flex items-center gap-1.5">{#if loading}<Spinner class="size-3.5" />{/if} Showing {rows.length} of {current.count}; scroll for more</span>
								</td></tr>
							{/if}
							{#if current?.running}
								<tr><td colspan="8" class="py-3 text-center text-caption text-fg-muted">
									<span class="inline-flex items-center gap-1.5"><Spinner class="size-3.5" /> {current.phase === 'searching' ? 'More results as ' + (current.pending.join(', ') || 'indexers') + ' answer…' : progress(current)}</span>
								</td></tr>
							{/if}
						</tbody>
					</table>
			{/if}
		</div>
	</Dialog.Content>
</Dialog.Root>

{#if tip}
	<div role="tooltip" class="pointer-events-none fixed z-(--z-tooltip) max-w-sm -translate-x-1/2 -translate-y-full rounded-sm bg-inverse px-2 py-1 text-caption text-inverse-fg inset-ring inset-ring-inverse-border"
		style="left: {tip.x}px; top: {tip.y - 6}px">
		{#each tip.lines as [a, b], i (i)}
			<div class="flex justify-between gap-6"><span>{a}</span>{#if b !== undefined}<span class="tabular-nums">{b}</span>{/if}</div>
		{/each}
	</div>
{/if}
