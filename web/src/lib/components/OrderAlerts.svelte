<script lang="ts">
	// A TMDB series' episode order check: its episode group lacks aired episodes, or XEM
	// confirms another order as TheTVDB's. Admins open the source dialog on the order to switch to.
	import * as Alert from '@pocket-id/ui/alert';
	import { Button } from '@pocket-id/ui/button';
	import { api, date, ep, undoable, type Item } from '$lib/api';
	import { isAdmin, session } from '$lib/session.svelte';
	import IconWarning from '~icons/solar/danger-triangle-linear';
	import IconInfo from '~icons/solar/info-circle-linear';

	// onchanged: the item changed (a suggestion dismissed or shown again)
	let { item, onopen, onchanged }: { item: Item; onopen: (group: string) => void; onchanged: () => void } = $props();

	const check = $derived(item.orderCheck);
	const missing = $derived(check?.missing ?? []);
	const shown = 4;
	// the × on the suggestion: dismissed for this series until XEM suggests another order (admins; undo in the toast)
	const suggestion = (dismissed: boolean) =>
		api('PUT', `/items/${item.id}/order-suggestion`, { dismissed }).then(onchanged);
	const dismiss = () => undoable(() => suggestion(true), 'Suggestion dismissed', () => suggestion(false));
</script>

{#if missing.length}
	<Alert.Root variant="warning" class="mt-4 max-w-3xl">
		<IconWarning />
		<Alert.Title>
			{check?.group ? `“${check.group}”` : 'This episode order'} lacks {missing.length} aired episode{missing.length === 1 ? '' : 's'} TMDB has
		</Alert.Title>
		<Alert.Description>
			<ul class="my-1.5 grid gap-0.5">
				{#each missing.slice(0, shown) as m (m.season + 'x' + m.number)}
					<li class="flex gap-2 text-caption">
						<span class="font-mono text-mono-s">{ep(m)}</span>
						<span class="min-w-0 truncate">{m.title || 'untitled'}</span>
						<span class="shrink-0 text-fg-muted">aired {date(m.airDate)}</span>
					</li>
				{/each}
				{#if missing.length > shown}<li class="text-caption text-fg-muted">and {missing.length - shown} more</li>{/if}
			</ul>
			<p class="text-caption">
				Numbers are TMDB's own order. ratatosk only knows the episodes of the order it follows, so these are not monitored, searched or
				grabbed. TMDB's episode groups are kept by hand: until someone adds them, switch to TMDB's own order or another one.
			</p>
			<p class="text-caption text-fg-muted">
				If episode orders keep causing trouble, TheTVDB is the recommended source for this metadata{session.user?.tvdb
					? ': pick it under Metadata source.'
					: '. Set RATATOSK_TVDB_API_KEY to turn it on.'}
			</p>
			{#if isAdmin()}
				<Button size="sm" variant="secondary" class="mt-1" onclick={() => onopen(check?.suggest?.group ?? '')}>Change episode order…</Button>
			{/if}
		</Alert.Description>
	</Alert.Root>
{/if}

{#if check?.suggest && !check.suggest.dismissed}
	<Alert.Root variant="info" class="mt-4 max-w-3xl" onDismiss={isAdmin() ? dismiss : undefined}>
		<IconInfo />
		<Alert.Title>XEM confirms “{check.suggest.name}” numbers this series as TheTVDB does</Alert.Title>
		<Alert.Description>
			<p class="text-caption">
				The order it follows now numbers it otherwise. With this one, XEM's scene numbering and names apply, so releases numbered as
				TheTVDB or the scene number them find their episodes. Switching re-matches the files; the preview shows what moves first.
			</p>
			{#if isAdmin()}
				<Button size="sm" class="mt-1" onclick={() => onopen(check.suggest!.group)}>Preview the switch…</Button>
			{/if}
		</Alert.Description>
	</Alert.Root>
{/if}
