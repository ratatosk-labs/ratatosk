<script lang="ts">
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import * as Dialog from '@pocket-id/ui/dialog';
	import * as Select from '@pocket-id/ui/select';
	import { Button } from '@pocket-id/ui/button';
	import { Switch } from '@pocket-id/ui/switch';
	import { Label } from '@pocket-id/ui/label';
	import { api, act, focusInput, libraries, type Kind, type Provider, type EpisodeGroup } from '$lib/api';
	import { loadConfig, profiles } from '$lib/config.svelte';
	import { ui, startSearch, paletteClass } from '$lib/ui.svelte';
	import { invalidateItems } from '$lib/items.svelte';
	import { librariesOn, searching, session } from '$lib/session.svelte';
	import MediaSearch, { type Found } from './MediaSearch.svelte';
	import KeyHints from './KeyHints.svelte';
	import Poster from './Poster.svelte';

	let kind = $state<Kind | 'any'>('series');
	let fromAny = $state(false); // the options were reached from the All tab; Back returns there
	let term = $state('');
	let picked = $state<Found | null>(null);
	let seriesType = $state('standard');
	let profile = $state('');
	let monitored = $state(true);
	let search = $state(true);
	let addButton = $state<HTMLElement | null>(null);
	// series: TMDB, or TheTVDB while its key is set; on TMDB, an episode order
	let provider = $state<Provider>('tmdb');
	let group = $state('');
	let groups = $state<EpisodeGroup[]>([]);
	const tvdbOn = $derived(!!session.user?.tvdb);
	// series and anime default to TheTVDB while it is on, else TMDB; a picked result keeps the provider
	// it was searched on
	const defaultProvider = (k: Kind | 'any'): Provider => (tvdbOn && k !== 'movie' ? 'tvdb' : 'tmdb');
	$effect(() => {
		if (!picked) provider = defaultProvider(kind);
	});
	// TMDB's episode orders for the picked series
	$effect(() => {
		const id = picked?.tmdbId;
		group = '';
		groups = [];
		if (!id || kind === 'movie' || provider !== 'tmdb') return;
		api<EpisodeGroup[]>('GET', '/episode-groups?tmdbId=' + id, undefined, { quiet: true })
			.then((g) => picked?.tmdbId === id && provider === 'tmdb' && (groups = g))
			.catch(() => {});
	});
	const providerLabel: Record<Provider, string> = { tmdb: 'TMDB', tvdb: 'TheTVDB' };
	const orderLabel = (id: string) => (id ? (groups.find((g) => g.id === id)?.name ?? id) : "TMDB's own");

	$effect(() => {
		if (ui.add) {
			kind = tabs.some((l) => l.kind === ui.add) ? ui.add : tabs[0].kind; // "any" with one library on, or a library that is off
			picked = null;
			fromAny = false;
			term = ui.addFrom?.term ?? ui.addTerm;
		} else (ui.addFrom = null), (ui.addTerm = '');
	});

	// only libraries that are on (with one, no All tab)
	const tabs: { kind: Kind | 'any'; label: string; one: string }[] = $derived(
		librariesOn().length > 1 ? [{ kind: 'any', label: 'All', one: 'media' }, ...librariesOn()] : librariesOn()
	);
	const lib = $derived(tabs.find((l) => l.kind === kind) ?? tabs[0]);
	const cycle = (back: boolean) => (kind = tabs[(tabs.findIndex((l) => l.kind === kind) + (back ? tabs.length - 1 : 1)) % tabs.length].kind);
	// the All tab's guess: a movie, anime by TVDB's "Anime" genre, else a series
	// (an anime guess becomes a series while the anime library is off)
	const guess = (f: Found): Kind =>
		f.kind === 'movie' ? 'movie' : f.anime && librariesOn().some((l) => l.kind === 'anime') ? 'anime' : 'series';

	async function pick(f: Found) {
		if (f.libraryId) {
			ui.add = null;
			return goto('/item/' + f.libraryId);
		}
		const cfg = await loadConfig();
		if (kind === 'any') (kind = guess(f)), (fromAny = true);
		const k = kind as Kind;
		seriesType = k === 'anime' ? 'anime' : 'standard';
		profile = { series: cfg.defaults.SeriesProfile, anime: cfg.defaults.AnimeProfile, movie: cfg.defaults.MovieProfile }[k];
		provider = f.provider ?? defaultProvider(k);
		picked = f;
		await tick();
		addButton?.focus(); // a second Enter adds
	}

	async function add() {
		const movie = kind === 'movie';
		const body = { kind: movie ? 'movie' : 'series', tvdbId: picked?.tvdbId, tmdbId: picked?.tmdbId, profile, monitored,
			search: false, path: ui.addFrom?.path, ...(movie ? {} : { seriesType, provider, episodeGroup: provider === 'tmdb' ? group : '' }) };
		let id = 0;
		if (await act(async () => (id = (await api<{ id: number }>('POST', '/items', body)).id), `Added ${picked?.title}`, `Adding ${picked?.title}…`)) {
			ui.add = null;
			invalidateItems();
			if (search && searching()) startSearch({ itemId: id });
			goto('/item/' + id);
		}
	}
</script>

<Dialog.Root open={ui.add !== null} onOpenChange={(o) => !o && (ui.add = null)}>
	<Dialog.Content class={paletteClass} showCloseButton={false} onOpenAutoFocus={focusInput}>
		<Dialog.Header class="sr-only">
			<Dialog.Title>Add {lib.one}</Dialog.Title>
			<Dialog.Description>Search by title or id and add it to the library.</Dialog.Description>
		</Dialog.Header>
		{#if picked}
			<div class="flex gap-4 p-4">
				<Poster src={picked.poster} title={picked.title} class="w-28 shrink-0" />
				<div class="grid flex-1 content-start gap-4">
					<div>
						<div class="truncate text-caption text-fg-muted" title={ui.addFrom?.path}>Add {lib.one}{ui.addFrom ? ' from ' + ui.addFrom.path.split('/').pop() : ''}</div>
						<div class="text-heading font-semibold">{picked.title} {picked.year ? `(${picked.year})` : ''}</div>
						<p class="mt-1 line-clamp-3 text-caption text-fg-muted">{picked.overview}</p>
					</div>
					<div class="grid grid-cols-2 gap-3">
						{#if kind === 'series'}
							<div class="grid gap-1.5">
								<Label>Type</Label>
								<Select.Root type="single" bind:value={seriesType}>
									<Select.Trigger>{seriesType}</Select.Trigger>
									<Select.Content>
										<Select.Item value="standard">standard</Select.Item>
										<Select.Item value="daily">daily</Select.Item>
									</Select.Content>
								</Select.Root>
							</div>
						{/if}
						<div class="grid gap-1.5">
							<Label>Profile</Label>
							<Select.Root type="single" bind:value={profile} disabled={profiles(kind as Kind).length < 2}>
								<Select.Trigger>{profile}</Select.Trigger>
								<Select.Content>
									{#each profiles(kind as Kind) as p (p)}<Select.Item value={p}>{p}</Select.Item>{/each}
								</Select.Content>
							</Select.Root>
						</div>
						{#if tvdbOn && kind !== 'movie'}
							<div class="grid gap-1.5">
								<Label>Source</Label>
								<Select.Root type="single" bind:value={provider}>
									<Select.Trigger>{providerLabel[provider]}</Select.Trigger>
									<Select.Content>
										<Select.Item value="tmdb">TMDB</Select.Item>
										<Select.Item value="tvdb">TheTVDB</Select.Item>
									</Select.Content>
								</Select.Root>
							</div>
						{/if}
						{#if kind !== 'movie' && provider === 'tmdb' && groups.length}
							<div class="col-span-2 grid gap-1.5">
								<Label>Episode order</Label>
								<Select.Root type="single" bind:value={group}>
									<Select.Trigger>{orderLabel(group)}</Select.Trigger>
									<Select.Content>
										<Select.Item value="">TMDB's own</Select.Item>
										{#each groups as g (g.id)}<Select.Item value={g.id}>{g.name} · {g.type}, {g.seasons} seasons</Select.Item>{/each}
									</Select.Content>
								</Select.Root>
							</div>
						{/if}
					</div>
					<div class="flex gap-6">
						<Label class="flex items-center gap-2"><Switch bind:checked={monitored} /> Monitored</Label>
						{#if searching()}<Label class="flex items-center gap-2"><Switch bind:checked={search} /> Search now</Label>{/if}
					</div>
					<div class="flex justify-end gap-2">
						<Button variant="ghost" onclick={() => ((picked = null), fromAny && ((kind = 'any'), (fromAny = false)))}>Back</Button>
						<Button bind:ref={addButton} onclick={add}>Add {lib.one}</Button>
					</div>
				</div>
			</div>
			<KeyHints hints={[['↵', 'add'], ['tab', 'next field'], ['esc', 'close']]} />
		{:else}
			<MediaSearch kind={kind === 'movie' ? 'movie' : kind === 'any' ? 'any' : 'series'} anime={kind === 'anime'} bind:term onpick={pick} ontab={cycle} {provider}
				mark={kind === 'any' ? (f) => libraries.find((l) => l.kind === guess(f))!.one : undefined}>
				{#snippet toolbar()}
					<div class="flex items-center gap-1 px-2 pt-2 pb-1">
						<span class="mr-1 text-caption font-medium text-fg-muted">Add</span>
						{#each tabs as l (l.kind)}
							<button
								tabindex="-1"
								class="rounded-xs px-2 py-0.5 text-caption transition-colors {kind === l.kind ? 'bg-fg/10 text-fg' : 'text-fg-muted hover:text-fg'}"
								onclick={() => (kind = l.kind)}>{l.label}</button
							>
						{/each}
						{#if tvdbOn && kind !== 'movie'}
							<span class="mr-1 ml-auto text-caption text-fg-muted">Series from</span>
							{#each [['tmdb', 'TMDB'], ['tvdb', 'TheTVDB']] as [p, label] (p)}
								<button
									tabindex="-1"
									class="rounded-xs px-2 py-0.5 text-caption transition-colors {provider === p ? 'bg-fg/10 text-fg' : 'text-fg-muted hover:text-fg'}"
									onclick={() => (provider = p as Provider)}>{label}</button
								>
							{/each}
						{/if}
					</div>
				{/snippet}
			</MediaSearch>
			<KeyHints hints={[['↑↓', 'navigate'], ['↵', 'select'], ['tab', 'all · series · anime · movies'], ['esc', 'close']]} />
		{/if}
	</Dialog.Content>
</Dialog.Root>
