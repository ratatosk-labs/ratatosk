<script lang="ts">
	import { goto } from '$app/navigation';
	import * as Command from '@pocket-id/ui/command';
	import { kindOf } from '$lib/api';
	import { isAdmin, pageOn } from '$lib/session.svelte';
	import { loadItems, itemList } from '$lib/items.svelte';
	import { ui } from '$lib/ui.svelte';
	import { pages } from './nav';
	import Poster from './Poster.svelte';
	import KeyHints from './KeyHints.svelte';
	import IconAdd from '~icons/solar/add-circle-linear';

	$effect(() => {
		if (ui.palette) loadItems(true);
	});
	const go = (href: string) => ((ui.palette = false), goto(href));

	let term = $state('');
	$effect(() => {
		if (!ui.palette) term = '';
	});

	// The palette filters itself (shouldFilter off): rendering every item (hundreds, each with a
	// poster) for the list's own matching made it lag. Media: the 10 most recently added until
	// something is typed, then up to 20 whose title and year hold every typed word; pages and
	// "Add media" likewise by their words. New media is only looked up in the add dialog.
	const words = $derived(term.toLowerCase().split(/\s+/).filter(Boolean));
	const matches = (text: string) => words.every((w) => text.toLowerCase().includes(w));
	const media = $derived.by(() => {
		const all = itemList();
		if (!words.length) return [...all].sort((a, b) => b.addedAt.localeCompare(a.addedAt)).slice(0, 10);
		return all.filter((i) => matches(`${i.title} ${i.year ?? ''}`)).slice(0, 20);
	});
	const shownPages = $derived(pages.filter((p) => pageOn(p.href) && matches(p.label)));
	// one entry: the add dialog asks which kind. A typed title that is not a page or the entry's
	// own words opens the dialog searching for it.
	const addWords = $derived(!words.length || matches('add media new series anime movie'));
	const addTerm = $derived(isAdmin() && !addWords && !shownPages.length ? term.trim() : '');
	const showAdd = $derived(isAdmin() && (addWords || !!addTerm));
	const openAdd = () => ((ui.palette = false), (ui.addTerm = addTerm), (ui.add = 'any'));
	const label = { series: 'Series', anime: 'Anime', movie: 'Movie' };
</script>

<svelte:window
	onkeydown={(e) => {
		if (e.key === 'k' && (e.metaKey || e.ctrlKey)) {
			e.preventDefault();
			ui.palette = !ui.palette;
		}
	}}
/>

<Command.Dialog bind:open={ui.palette} shouldFilter={false} title="Search" description="Find media, pages and actions">
	<Command.Input placeholder="Search media, pages, actions…" bind:value={term} />
	<Command.List class="max-h-[60vh]">
		{#if !media.length && !shownPages.length && !showAdd}
			<div class="py-6 text-center text-control text-fg-muted">Nothing found.</div>
		{/if}
		{#if media.length}
			<Command.Group heading={words.length ? 'Media' : 'Recently added'}>
				{#each media as i (i.id)}
					<Command.Item value="item {i.id}" onSelect={() => go('/item/' + i.id)}>
						<Poster src={i.meta.poster} title="" class="w-6 shrink-0 rounded-xs" />
						<span class="truncate">{i.title}</span>
						<span class="text-fg-muted">{i.year ?? ''}</span>
						<Command.Shortcut>{label[kindOf(i)]}</Command.Shortcut>
					</Command.Item>
				{/each}
			</Command.Group>
		{/if}
		{#if showAdd}
			<Command.Group heading="Add">
				<Command.Item value="add media" onSelect={openAdd}>
					{#if addTerm}
						<IconAdd /> Add “<span class="truncate">{addTerm}</span>”… <span class="text-fg-muted">series, anime or movie</span>
					{:else}
						<IconAdd /> Add media… <span class="text-fg-muted">series, anime or movie</span>
					{/if}
				</Command.Item>
			</Command.Group>
		{/if}
		{#if shownPages.length}
			<Command.Group heading="Pages">
				{#each shownPages as p (p.href)}
					<Command.Item value="page {p.href}" onSelect={() => go(p.href)}><p.icon /> {p.label}</Command.Item>
				{/each}
			</Command.Group>
		{/if}
	</Command.List>
	<KeyHints hints={[['↑↓', 'navigate'], ['↵', 'open'], ['esc', 'close']]} />
</Command.Dialog>
