<script lang="ts" module>
	import type { Provider } from '$lib/api';

	export type Found = {
		kind: string;
		tvdbId?: number;
		tmdbId?: number;
		title: string;
		year?: number;
		overview?: string;
		poster?: string;
		network?: string;
		status?: string;
		libraryId?: number;
		outside?: boolean; // the library item is outside the roots
		queued?: number; // its downloads in the queue
		anime?: boolean;
		provider?: Provider; // series: the metadata provider searched
	};
</script>

<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import * as InputGroup from '@pocket-id/ui/input-group';
	import { Spinner } from '@pocket-id/ui/spinner';
	import { Badge } from '@pocket-id/ui/badge';
	import { api, providerId } from '$lib/api';
	import Poster from './Poster.svelte';
	import IconSearch from '~icons/solar/magnifer-linear';

	let {
		kind,
		term = $bindable(''),
		onpick,
		mark,
		anime = false,
		ontab,
		toolbar,
		provider = 'tmdb'
	}: {
		kind: 'series' | 'movie' | 'any'; // any: series and movies together
		term?: string;
		onpick: (f: Found) => void;
		mark?: (f: Found) => string; // an extra badge for a result
		anime?: boolean; // list anime (TVDB genre) first, the rest folded away
		ontab?: (back: boolean) => void; // Tab in the search box (switches media type)
		toolbar?: Snippet; // between the search box and the results
		provider?: Provider; // where series are searched
	} = $props();

	let results = $state<Found[] | null>(null);
	let searching = $state(false);
	let searched = $state(''); // the term the results are for
	let failed = $state(''); // why the last search failed
	let showAll = $state(false);
	const shown = $derived(!anime || showAll ? (results ?? []) : (results ?? []).filter((r) => r.anime));
	const hidden = $derived(anime && !showAll ? (results ?? []).length - shown.length : 0);
	const idHint = $derived(kind === 'movie' ? 'tmdb:id' : provider === 'tvdb' ? 'tvdb:id' : 'tmdb:id or tvdb:id');

	// Keyboard: focus stays in the search box; arrows move a highlight through the results.
	let active = $state(-1);
	let rows = $state<HTMLButtonElement[]>([]);
	$effect(() => {
		active = shown.length ? 0 : -1; // the top result is preselected
	});
	$effect(() => {
		if (active >= 0) rows[active]?.scrollIntoView({ block: 'nearest' });
	});
	function keys(e: KeyboardEvent) {
		if (e.key === 'ArrowDown' && shown.length) {
			e.preventDefault();
			active = Math.min(active + 1, shown.length - 1);
		} else if (e.key === 'ArrowUp' && active >= 0) {
			e.preventDefault();
			active--;
		} else if (e.key === 'Enter') {
			e.preventDefault();
			if (active >= 0 && term.trim() === searched) onpick(shown[active]);
			else search();
		} else if (e.key === 'Tab' && ontab) {
			e.preventDefault();
			ontab(e.shiftKey);
		} else if (e.key === 'Escape' && active >= 0) {
			e.preventDefault();
			e.stopPropagation();
			active = -1;
		}
	}

	let seq = 0;
	let timer: ReturnType<typeof setTimeout> | undefined;

	// search runs now; the latest request wins, older answers are dropped.
	async function search() {
		clearTimeout(timer);
		const q = term.trim();
		if (!q) return;
		const mine = ++seq;
		searching = true;
		let found: Found[] = [];
		let err = '';
		try {
			const look = (k: string) =>
				api<Found[]>('GET', `/lookup?kind=${k}&provider=${provider}&term=${encodeURIComponent(q)}`, undefined, { quiet: true });
			if (kind === 'any') {
				const [s, m] = await Promise.all([look('series'), look('movie')]);
				// interleaved: each list is in its service's order of relevance
				for (let i = 0; i < Math.max(s.length, m.length); i++) found.push(...[s[i], m[i]].filter(Boolean));
			} else found = await look(kind);
		} catch (e) {
			err = e instanceof Error ? e.message : String(e);
		}
		if (mine !== seq) return;
		results = found;
		failed = err;
		searched = q;
		searching = false;
	}
	// Typing searches after a short pause; old results stay until new ones arrive.
	$effect(() => {
		const q = term.trim();
		untrack(() => {
			clearTimeout(timer);
			if (!q) {
				seq++;
				[results, searched, searching] = [null, '', false];
			} else if (q !== searched) timer = setTimeout(search, 300);
		});
		return () => clearTimeout(timer);
	});
	// A new media type or provider searches again right away.
	$effect(() => {
		kind;
		provider;
		untrack(() => {
			showAll = false;
			searched = '';
			if (term.trim()) search();
			else results = null;
		});
	});
</script>

<div class="p-1 pb-0">
	<InputGroup.Root class="h-9 rounded-sm bg-fg/5">
		<!-- svelte-ignore a11y_autofocus -->
		<InputGroup.Input bind:value={term} autofocus placeholder={kind === 'any' ? 'Search by title, or tmdb:id / tvdb:id' : `Search by title, or ${idHint}`} onkeydown={keys} />
		<InputGroup.Addon>
			{#if searching}<Spinner class="size-4" />{:else}<IconSearch class="size-4 shrink-0 opacity-50" />{/if}
		</InputGroup.Addon>
	</InputGroup.Root>
</div>
{@render toolbar?.()}
<div class="h-[26rem] scroll-py-1 overflow-y-auto p-1 [scrollbar-width:thin]">
	{#if !results}
		<p class="py-10 text-center text-caption text-fg-muted">{searching ? 'Searching…' : 'Type to search.'}</p>
	{:else if failed}
		<div class="px-6 py-10 text-center text-caption text-fg-muted">
			<div class="text-danger-fg">The metadata service did not answer this search.</div>
			<div class="mt-1 break-words">{failed}</div>
			<div class="mt-2">Press ↵ to try again.</div>
		</div>
	{:else if !shown.length && !hidden}
		<p class="py-10 text-center text-caption text-fg-muted">Nothing found.</p>
	{/if}
	{#each shown as r, i (r.kind + providerId(r))}
		<button
			bind:this={rows[i]}
			tabindex="-1"
			class="flex w-full items-center gap-3 rounded-sm px-2.5 py-1.5 text-left text-control {i === active ? 'bg-fg/6' : ''}"
			onmousemove={() => (active = i)}
			onclick={() => onpick(r)}
		>
			<Poster src={r.poster} title={r.title} class="w-9 shrink-0 rounded-xs" />
			<div class="min-w-0 flex-1">
				<div class="truncate">
					{r.title} <span class="text-fg-muted">{r.year ?? ''}</span>
					{#if r.anime && !anime && kind !== 'any'}<span class="ml-1 text-caption text-fg-muted">· anime</span>{/if}
				</div>
				<div class="line-clamp-1 text-caption text-fg-muted">{r.network ? r.network + ' · ' : ''}{r.overview ?? ''}</div>
			</div>
			{#if mark?.(r)}<Badge variant="outline" class="shrink-0">{mark(r)}</Badge>{/if}
			{#if r.queued}<Badge variant="muted" class="shrink-0">{r.queued} in queue</Badge>{/if}
			{#if r.libraryId}<Badge variant="success" class="shrink-0">In library</Badge>{/if}
			<span class="shrink-0 font-mono text-mono-s text-fg-subtle">{providerId(r)}</span>
		</button>
	{/each}
	{#if hidden > 0}
		<button class="w-full rounded-sm px-2.5 py-2 text-left text-caption text-fg-muted hover:text-fg" onclick={() => (showAll = true)}>
			Show {hidden} result{hidden === 1 ? '' : 's'} not tagged as anime
		</button>
	{/if}
</div>
