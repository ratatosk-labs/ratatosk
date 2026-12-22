<script lang="ts">
	import * as Dialog from '@pocket-id/ui/dialog';
	import * as Select from '@pocket-id/ui/select';
	import { Badge } from '@pocket-id/ui/badge';
	import { Button } from '@pocket-id/ui/button';
	import { Input } from '@pocket-id/ui/input';
	import { page } from '$app/state';
	import { tick } from 'svelte';
	import { api, act, ago } from '$lib/api';
	import { isAdmin } from '$lib/session.svelte';
	import { invalidateConfig } from '$lib/config.svelte';
	import IconLink from '~icons/solar/square-top-down-linear';
	import IconAdd from '~icons/solar/add-circle-linear';
	import IconClose from '~icons/solar/close-circle-linear';
	import IconWarning from '~icons/solar/danger-triangle-linear';
	import IconReset from '~icons/solar/restart-linear';
	import IconUpdate from '~icons/solar/round-alt-arrow-up-linear';

	// SPEC M10: TRaSH profiles per library; the details live on TRaSH's site
	type Override = { format: string; name: string; trashScore: number | null; score: number; gone?: boolean };
	type Update = { ref: string; summary: string[] | null; upgrades: number; compare?: string; blocked?: string };
	type Profile = {
		trashId?: string;
		name: string;
		description?: string;
		url?: string;
		more?: boolean;
		used: boolean;
		items?: number;
		default?: boolean;
		ref?: string;
		overrides?: Override[];
		update?: Update;
	};
	type View = {
		managed: boolean;
		official: boolean;
		repo: string;
		head: { ref?: string; checked?: string; error?: string };
		ref: string;
		libraries: { library: string; profiles: Profile[] }[];
	};
	type Format = { id: string; name: string; score: number | null };

	const titles: Record<string, string> = { series: 'Series', anime: 'Anime', movie: 'Movies' };
	// one library at a time, as tabs; the tab is in the URL so a reload keeps it
	const tab = $derived(titles[page.url.searchParams.get('library') ?? ''] ? page.url.searchParams.get('library')! : 'series');
	let view = $state<View | null>(null);
	let open = $state<Record<string, boolean>>({}); // library -> "more" unfolded
	// search by name: every word must appear ("german uhd"); folded profiles are searched too
	let search = $state('');
	const words = $derived(search.toLowerCase().split(/\s+/).filter(Boolean));
	const found = (p: Profile) => words.every((w) => p.name.toLowerCase().includes(w));
	const canEdit = $derived(isAdmin() && !!view?.managed);

	$effect(() => {
		api<View>('GET', '/profiles').then((v) => (view = v));
	});

	// TRaSH's "Quality Profile that covers:\n- WEBDL: 1080p\n- Bluray: 720p" as "WEBDL: 1080p · Bluray: 720p"
	const covers = (d: string) =>
		d.split('\n').filter((l) => l.trim() && !l.trim().endsWith(':')).map((l) => l.replace(/^\s*-\s*/, '')).join(' · ');
	// a change answers with the new page; other pages' profile lists (Add, item settings) reload
	const changed = async (p: Promise<View>) => {
		view = await p;
		invalidateConfig();
	};
	const path = (lib: string, p: Profile) => `/profiles/${lib}/${p.trashId}`;
	// stopping a profile: its items go to another profile of the library, the default unless picked
	let stopping = $state<{ lib: string; profile: Profile; others: string[] } | null>(null);
	let moveTo = $state('');
	function askStop(lib: string, p: Profile) {
		const others = view!.libraries.find((l) => l.library === lib)!.profiles.filter((o) => o.used && o.trashId !== p.trashId);
		moveTo = others.find((o) => o.default)?.name ?? others[0]?.name ?? '';
		stopping = { lib, profile: p, others: others.map((o) => o.name) };
	}
	async function stop() {
		if (!stopping) return;
		const { lib, profile: p } = stopping;
		const items = p.items ? `; ${p.items} item${p.items === 1 ? '' : 's'} moved to ${moveTo}` : '';
		const ok = await act(
			() => changed(api<View>('POST', `${path(lib, p)}/stop`, { moveTo })),
			`${p.name} is no longer used${items}${p.overrides?.length ? '; your scores are kept' : ''}`,
			'Checking against TRaSH…'
		);
		if (ok) stopping = null;
	}
	// an update from TRaSH: the icon opens its details, taken on confirm
	let updating = $state<{ lib: string; profile: Profile } | null>(null);
	async function update() {
		if (!updating) return;
		const { lib, profile: p } = updating;
		const ok = await act(() => changed(api<View>('POST', `${path(lib, p)}/update`)), `${p.name} updated`, 'Checking against TRaSH…');
		if (ok) updating = null;
	}
	async function run(lib: string, p: Profile, action: string, done: string) {
		await act(() => changed(api<View>('POST', `${path(lib, p)}/${action}`)), done, 'Checking against TRaSH…');
	}

	// the override dialog: pick a format, set a score
	let picking = $state<{ lib: string; profile: Profile } | null>(null);
	let formats = $state<Format[]>([]);
	let query = $state('');
	let chosen = $state<Format | null>(null);
	let score = $state<number | null>(null); // a number input binds a number
	const shown = $derived(formats.filter((f) => f.name.toLowerCase().includes(query.trim().toLowerCase())).slice(0, 100));
	// keyboard as in the media search: focus stays in the box, arrows move the highlight (the top
	// result is preselected), Enter takes it; then type the score and Enter saves
	let active = $state(-1);
	let rows = $state<HTMLButtonElement[]>([]);
	let queryInput = $state<HTMLInputElement | null>(null);
	let scoreInput = $state<HTMLInputElement | null>(null);
	$effect(() => {
		active = shown.length ? 0 : -1;
	});
	$effect(() => {
		if (active >= 0) rows[active]?.scrollIntoView({ block: 'nearest' });
	});
	async function choose(f: Format) {
		chosen = f;
		score = f.score ?? 0;
		await tick();
		scoreInput?.focus();
		scoreInput?.select();
	}
	async function back() {
		chosen = null;
		await tick();
		queryInput?.focus();
	}
	function keys(e: KeyboardEvent) {
		if (e.key === 'ArrowDown' && shown.length) {
			e.preventDefault();
			active = Math.min(active + 1, shown.length - 1);
		} else if (e.key === 'ArrowUp' && active > 0) {
			e.preventDefault();
			active--;
		} else if (e.key === 'Enter' && active >= 0) {
			e.preventDefault();
			choose(shown[active]);
		}
	}
	async function pick(lib: string, profile: Profile) {
		picking = { lib, profile };
		query = '';
		chosen = null;
		formats = await api<Format[]>('GET', `${path(lib, profile)}/formats`);
	}
	async function saveOverride() {
		if (!picking || !chosen || score === null || !Number.isFinite(score)) return;
		const { lib, profile } = picking;
		const ok = await act(
			() => changed(api<View>('PUT', `${path(lib, profile)}/overrides/${chosen!.id}`, { score })),
			`${chosen.name}: ${score}`
		);
		if (ok) picking = null;
	}
	async function resetOverrides(lib: string, p: Profile) {
		await act(() => changed(api<View>('DELETE', `${path(lib, p)}/overrides`)), `${p.name}: TRaSH's scores again`);
	}
	async function removeOverride(lib: string, p: Profile, o: Override) {
		await act(() => changed(api<View>('DELETE', `${path(lib, p)}/overrides/${o.format}`)), `${o.name}: back to TRaSH's score`);
	}
</script>

<h1 class="text-display-s font-semibold tracking-tight">Profiles</h1>
{#if view}
	<p class="mt-1 text-fg-muted">
		{#if view.managed}
			TRaSH quality profiles per library. When TRaSH changes one you use, it is offered here as an update.
		{:else}
			Set in the config file, so this page only shows them. Without a <code>profiles</code> section, they are picked here.
		{/if}
	</p>
	{#if !view.official}
		<p class="mt-4 flex gap-2 rounded-lg border border-border bg-fill-muted p-3 text-control">
			<IconWarning class="mt-0.5 size-4 shrink-0 text-warning-fg" />
			<span>Profiles come from <code class="break-all">{view.repo}</code>, not TRaSH's own repository, so they may differ from what the TRaSH site describes.</span>
		</p>
	{/if}
	{#if view.managed}
		<p class="mt-2 text-caption text-fg-muted">
			TRaSH checked {view.head.checked ? ago(view.head.checked) : 'not yet'}{view.head.ref ? ` · newest commit ${view.head.ref.slice(0, 7)}` : ''}
			{#if view.head.error}<span class="text-danger-fg"> · {view.head.error}</span>{/if}
		</p>
	{/if}

	<div class="mt-6 flex flex-wrap items-center gap-3">
	<nav class="flex gap-1" aria-label="Libraries">
		{#each view.libraries as l (l.library)}
			<a href="?library={l.library}" data-sveltekit-noscroll data-sveltekit-replacestate
				class="flex items-center gap-1.5 rounded-xs px-2.5 py-1 text-control transition-colors {l.library === tab ? 'bg-fg/10 text-fg' : 'text-fg-muted hover:text-fg'}">
				{titles[l.library]}
				{#if l.profiles.some((p) => p.update && !p.update.blocked)}<span class="size-1.5 rounded-full bg-warning-fg" title="Update from TRaSH"></span>{/if}
			</a>
		{/each}
	</nav>
	<Input bind:value={search} placeholder="Search profiles" aria-label="Search profiles" class="ml-auto w-56" />
	</div>
	{#each view.libraries.filter((l) => l.library === tab) as l (l.library)}
		{@const main = [...l.profiles.filter((p) => p.used), ...l.profiles.filter((p) => !p.used && !p.more)]}
		{@const more = l.profiles.filter((p) => !p.used && p.more)}
		<div class="mt-4 flex flex-col divide-y divide-border rounded-xl border border-border bg-fg/3">
			{#each words.length ? [...main, ...more].filter(found) : open[l.library] ? [...main, ...more] : main as p (p.trashId ?? p.name)}
				<div class="flex flex-col gap-2 px-4 py-3 {p.used ? '' : 'text-fg-muted'}">
					<div class="flex flex-wrap items-center gap-2">
						<span class="font-medium {p.used ? 'text-fg' : ''}">{p.name}</span>
						{#if p.default}<Badge variant="success">default</Badge>{:else if p.used}<Badge variant="muted">in use</Badge>{/if}
						{#if p.used}<span class="text-caption text-fg-muted">{p.items ?? 0} item{p.items === 1 ? '' : 's'}</span>{/if}
						{#if p.url}
							<a href={p.url} target="_blank" rel="noreferrer" class="inline-flex items-center gap-1 text-caption hover:underline">
								TRaSH guide <IconLink class="size-3" />
							</a>
						{/if}
						{#if canEdit || p.update}
							<div class="ml-auto flex items-center gap-1">
								{#if !canEdit}
									<!-- viewers see updates too, without the buttons -->
								{:else if !p.used}
									<Button size="sm" variant="ghost" onclick={() => run(l.library, p, 'default', `${p.name} is used and the default`)}>Make default</Button>
									<Button size="sm" variant="outline" onclick={() => run(l.library, p, 'use', `${p.name} is used for ${titles[l.library].toLowerCase()}`)}>Use</Button>
								{:else if !p.default}
									<Button size="sm" variant="ghost" onclick={() => run(l.library, p, 'default', `${p.name} is the default`)}>Make default</Button>
									<Button size="sm" variant="ghost" onclick={() => askStop(l.library, p)}>Stop using</Button>
								{/if}
								{#if p.update}
									<Button size="icon-sm" variant="ghost" class="text-warning-fg" onclick={() => (updating = { lib: l.library, profile: p })}
										aria-label="Update from TRaSH" title="Update from TRaSH"><IconUpdate /></Button>
								{/if}
							</div>
						{/if}
					</div>
					{#if p.description}<p class="text-caption text-fg-muted" title={p.description}>{covers(p.description)}</p>{/if}

					<!-- a profile out of use keeps its scores for when it is used again -->
					{#if p.overrides?.length || (p.used && canEdit)}
						<div class="flex flex-wrap items-center gap-2 text-caption">
							<span class="text-fg-muted">{p.used ? 'Your scores' : 'Kept scores'}</span>
							{#each p.overrides ?? [] as o (o.format)}
								<span class="inline-flex items-center gap-1 rounded-md border border-border px-2 py-0.5 {o.gone ? 'text-danger-fg' : ''}"
									title={o.gone ? 'TRaSH no longer has this format' : o.trashScore === null ? 'Not in TRaSH\'s profile: added with your score' : ''}>
									{o.name}
									{#if o.trashScore !== null}<span class="text-fg-muted tabular-nums">{o.trashScore} →</span>{/if}
									<span class="tabular-nums">{o.score}</span>
									{#if canEdit}
										<button class="text-fg-muted hover:text-fg" aria-label="Back to TRaSH's score" onclick={() => removeOverride(l.library, p, o)}>
											<IconClose class="size-3.5" />
										</button>
									{/if}
								</span>
							{/each}
							{#if canEdit && p.overrides?.length}
								<Button size="icon-sm" variant="ghost" onclick={() => resetOverrides(l.library, p)} aria-label="Back to TRaSH's scores" title="Back to TRaSH's scores (drops all of yours)"><IconReset /></Button>
							{/if}
							{#if canEdit && p.used}
								<Button size="sm" variant="ghost" onclick={() => pick(l.library, p)}><IconAdd /> Override a format</Button>
							{/if}
						</div>
					{/if}

				</div>
			{/each}
			{#if words.length && ![...main, ...more].some(found)}
				<p class="px-4 py-3 text-control text-fg-muted">No {titles[l.library].toLowerCase()} profile matches “{search.trim()}”.</p>
			{:else if more.length && !words.length}
				<button class="px-4 py-2 text-left text-caption text-fg-muted hover:text-fg" onclick={() => (open[l.library] = !open[l.library])}>
					{open[l.library] ? 'Fewer profiles' : `${more.length} more: regional and special profiles`}
				</button>
			{/if}
		</div>
	{/each}
{/if}

<Dialog.Root open={updating !== null} onOpenChange={(o) => !o && (updating = null)}>
	<Dialog.Content class="max-w-lg">
		{#if updating?.profile.update}
			{@const u = updating.profile.update}
			<Dialog.Header>
				<Dialog.Title>Update {updating.profile.name}?</Dialog.Title>
				<Dialog.Description>
					TRaSH changed this profile since commit {updating.profile.ref?.slice(0, 7)}; the update takes it to {u.ref.slice(0, 7)}.
				</Dialog.Description>
			</Dialog.Header>
			{#if u.blocked}
				<p class="text-control text-fg-muted">{u.blocked}</p>
			{:else}
				<ul class="list-disc ps-5 text-control">
					{#each u.summary ?? [] as s (s)}<li>{s}</li>{/each}
				</ul>
				<p class="text-control {u.upgrades ? 'text-warning-fg' : 'text-fg-muted'}">
					{u.upgrades
						? `${u.upgrades} file${u.upgrades === 1 ? '' : 's'} would fall below the cutoff and be upgraded.`
						: 'No files would be upgraded.'}
				</p>
			{/if}
			{#if u.compare}
				<a href={u.compare} target="_blank" rel="noreferrer" class="inline-flex w-fit items-center gap-1 self-start text-caption text-fg-muted hover:underline">
					What changed on GitHub <IconLink class="size-3" />
				</a>
			{/if}
			<Dialog.Footer>
				<Button variant="ghost" onclick={() => (updating = null)}>{canEdit && !u.blocked ? 'Cancel' : 'Close'}</Button>
				{#if canEdit && !u.blocked}<Button onclick={update}>Use update</Button>{/if}
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root open={stopping !== null} onOpenChange={(o) => !o && (stopping = null)}>
	<Dialog.Content class="max-w-md">
		<Dialog.Header>
			<Dialog.Title>Stop using {stopping?.profile.name}?</Dialog.Title>
			<Dialog.Description>
				{stopping?.profile.items
					? stopping.profile.items === 1
						? '1 item uses it. It moves to the profile you pick below.'
						: `${stopping.profile.items} items use it. They move to the profile you pick below.`
					: 'No items use it.'}
				{stopping?.profile.overrides?.length ? 'Your scores are kept for when you use it again.' : ''}
			</Dialog.Description>
		</Dialog.Header>
		{#if stopping?.profile.items}
			<div class="grid gap-1.5">
				<span class="text-control font-medium">Move them to</span>
				<Select.Root type="single" bind:value={moveTo}>
					<Select.Trigger aria-label="Move them to">{moveTo}</Select.Trigger>
					<Select.Content>
						{#each stopping.others as name (name)}<Select.Item value={name}>{name}</Select.Item>{/each}
					</Select.Content>
				</Select.Root>
			</div>
		{/if}
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (stopping = null)}>Cancel</Button>
			<Button onclick={stop}>Stop using</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root open={picking !== null} onOpenChange={(o) => !o && (picking = null)}>
	<Dialog.Content class="max-w-lg">
		<Dialog.Header>
			<Dialog.Title>Override a format</Dialog.Title>
			<Dialog.Description>{picking?.profile.name}: your score replaces TRaSH's, also after updates.</Dialog.Description>
		</Dialog.Header>
		{#if chosen}
			<form class="flex items-center gap-2" onsubmit={(e) => (e.preventDefault(), saveOverride())}>
				<span class="flex-1 font-medium">{chosen.name} <span class="text-caption text-fg-muted">TRaSH: {chosen.score ?? 'not in this profile'}</span></span>
				<Input bind:ref={scoreInput} bind:value={score} type="number" class="w-32" aria-label="Score" autofocus />
			</form>
		{:else}
			<Input bind:ref={queryInput} bind:value={query} onkeydown={keys} placeholder="Find a format (AV1, x265, DV…)" aria-label="Find a format" autofocus />
			<div class="max-h-80 overflow-y-auto pr-3">
				{#each shown as f, i (f.id)}
					<button bind:this={rows[i]} tabindex="-1" onmousemove={() => (active = i)} onclick={() => choose(f)}
						class="flex w-full items-center justify-between rounded-md px-2 py-1.5 text-left {i === active ? 'bg-fg/6' : ''}">
						<span>{f.name}</span><span class="text-caption text-fg-muted tabular-nums">{f.score ?? ''}</span>
					</button>
				{/each}
			</div>
		{/if}
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (chosen ? back() : (picking = null))}>{chosen ? 'Back' : 'Cancel'}</Button>
			{#if chosen}<Button onclick={saveOverride}>Save</Button>{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
