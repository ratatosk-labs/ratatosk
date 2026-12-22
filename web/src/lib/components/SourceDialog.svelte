<script lang="ts">
	import * as Dialog from '@pocket-id/ui/dialog';
	import * as Select from '@pocket-id/ui/select';
	import { Button } from '@pocket-id/ui/button';
	import { Label } from '@pocket-id/ui/label';
	import { Spinner } from '@pocket-id/ui/spinner';
	import { tick } from 'svelte';
	import { api, act, type Item, type Provider, type EpisodeGroup } from '$lib/api';

	type Source = { provider: Provider; episodeGroup: string; tvdbOn: boolean; tmdbId?: number; tvdbId?: number; groups: EpisodeGroup[] };
	type FilePlan = { fileId: number; path: string; from: string[]; to: string[] };
	type Plan = { title: string; episodes: number; files: FilePlan[]; kept: number; moved: number; left: number };

	// preselect: open on this TMDB order ('': TMDB's own) and preview it, from the series page's order alerts
	let { open = $bindable(false), item, preselect, onchanged }: { open?: boolean; item: Item; preselect?: string; onchanged: () => void } = $props();

	let source = $state<Source | null>(null);
	let failed = $state('');
	let provider = $state<Provider>('tmdb');
	let group = $state('');
	let plan = $state<Plan | null>(null);
	let planning = $state(false);

	$effect(() => {
		if (!open) return;
		[source, plan, failed] = [null, null, ''];
		api<Source>('GET', `/items/${item.id}/source`, undefined, { quiet: true })
			.then((s) => {
				source = s;
				const pick = preselect !== undefined && s.tmdbId && (s.provider !== 'tmdb' || preselect !== s.episodeGroup);
				[provider, group] = pick ? ['tmdb', preselect!] : [s.provider, s.episodeGroup];
				if (pick) tick().then(preview);
			})
			.catch((e) => (failed = e instanceof Error ? e.message : String(e)));
	});
	const unchanged = $derived(!!source && provider === source.provider && (provider === 'tvdb' || group === source.episodeGroup));
	const orderLabel = (id: string) => (id ? (source?.groups.find((g) => g.id === id)?.name ?? id) : "TMDB's own");
	// what the order check says of an order: XEM confirms it, or (the followed group) it lacks aired episodes
	const note = (id: string) =>
		item.orderCheck?.suggest?.group === id
			? 'matches TheTVDB (XEM)'
			: id && id === source?.episodeGroup && item.orderCheck?.missing?.length
				? `lacks ${item.orderCheck.missing.length} aired`
				: '';

	// any change of choice drops the preview
	$effect(() => {
		provider;
		group;
		plan = null;
	});

	async function preview() {
		planning = true;
		try {
			plan = await api<Plan>('POST', `/items/${item.id}/source`, { provider, episodeGroup: provider === 'tmdb' ? group : '', dryRun: true });
		} finally {
			planning = false;
		}
	}
	async function apply() {
		const label = provider === 'tmdb' ? 'TMDB' + (group ? ', ' + orderLabel(group) : '') : 'TheTVDB';
		if (await act(() => api('POST', `/items/${item.id}/source`, { provider, episodeGroup: provider === 'tmdb' ? group : '' }), `${item.title} now follows ${label}`, 'Changing the metadata source…')) {
			open = false;
			onchanged();
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-w-2xl sm:top-[8vh] sm:translate-y-0">
		<Dialog.Header>
			<Dialog.Title>Metadata source</Dialog.Title>
			<Dialog.Description>
				Where {item.title}'s seasons and episodes come from. A change re-matches the files by air date and title; files nothing matches
				are left for you to map. Names on disk stay until you rename.
			</Dialog.Description>
		</Dialog.Header>
		{#if failed}
			<p class="text-caption text-danger-fg">{failed}</p>
		{:else if !source}
			<p class="flex items-center gap-2 text-caption text-fg-muted"><Spinner class="size-3.5" /> Loading…</p>
		{:else}
			<div class="grid grid-cols-2 gap-3">
				<div class="grid content-start gap-1.5">
					<Label>Provider</Label>
					<Select.Root type="single" bind:value={provider} disabled={!source.tvdbOn && source.provider === 'tmdb'}>
						<Select.Trigger>{provider === 'tmdb' ? 'TMDB' : 'TheTVDB'}</Select.Trigger>
						<Select.Content>
							<Select.Item value="tmdb" disabled={!source.tmdbId}>TMDB{source.tmdbId ? '' : ' (not found there)'}</Select.Item>
							<Select.Item value="tvdb" disabled={!source.tvdbOn || !source.tvdbId}>TheTVDB{source.tvdbOn ? '' : ' (off: no API key)'}</Select.Item>
						</Select.Content>
					</Select.Root>
				</div>
				{#if provider === 'tmdb'}
					<div class="grid content-start gap-1.5">
						<Label>Episode order</Label>
						<Select.Root type="single" bind:value={group} disabled={!source.groups.length}>
							<Select.Trigger>{orderLabel(group)}</Select.Trigger>
							<Select.Content>
								<Select.Item value="">TMDB's own{#if note('')}<span class="ml-auto pl-2 text-caption text-(--success-fg)">{note('')}</span>{/if}</Select.Item>
								{#each source.groups as g (g.id)}
									{@const n = note(g.id)}
									<Select.Item value={g.id}>{g.name} · {g.type}, {g.seasons} seasons{#if n}<span class="ml-auto pl-2 text-caption {n.startsWith('lacks') ? 'text-warning-fg' : 'text-(--success-fg)'}">{n}</span>{/if}</Select.Item>
								{/each}
							</Select.Content>
						</Select.Root>
						{#if !source.groups.length}<span class="text-caption text-fg-muted">TMDB has no other episode orders for this series.</span>{/if}
						{#if note(group) === 'matches TheTVDB (XEM)'}<span class="text-caption text-(--success-fg)">XEM confirms this order numbers the series as TheTVDB does.</span>
						{:else if note(group)}<span class="text-caption text-warning-fg">It lacks {item.orderCheck?.missing?.length} aired episodes TMDB has: they are not searched or grabbed.</span>{/if}
					</div>
				{/if}
			</div>
			{#if plan}
				<div class="grid gap-2">
					<p class="text-caption">
						{plan.episodes} episodes. Files: {plan.kept} keep their numbers, {plan.moved} move,
						<span class={plan.left ? 'text-warning-fg' : ''}>{plan.left} left to map by hand</span>.
					</p>
					<div class="max-h-72 overflow-y-auto rounded-sm border border-border [scrollbar-width:thin]">
						{#each plan.files.filter((f) => f.from.join() !== f.to.join()) as f (f.fileId)}
							<div class="flex items-center gap-3 border-b border-border px-3 py-1.5 text-caption last:border-0">
								<span class="min-w-0 flex-1 truncate font-mono text-mono-s" title={f.path}>{f.path}</span>
								<span class="shrink-0 font-mono text-mono-s text-fg-muted">{f.from.join(' ') || '–'}</span>
								<span class="shrink-0">→</span>
								<span class="shrink-0 font-mono text-mono-s {f.to.length ? '' : 'text-warning-fg'}">{f.to.join(' ') || 'left over'}</span>
							</div>
						{:else}
							<p class="px-3 py-2 text-caption text-fg-muted">Every file keeps its episodes.</p>
						{/each}
					</div>
				</div>
			{/if}
		{/if}
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (open = false)}>Cancel</Button>
			{#if plan}
				<Button onclick={apply}>Change source</Button>
			{:else}
				<Button onclick={preview} disabled={!source || unchanged || planning}>{#if planning}<Spinner class="size-3.5" />{/if} Preview</Button>
			{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
