<script lang="ts">
	import { Button } from '@pocket-id/ui/button';
	import { session, isAdmin } from '$lib/session.svelte';
	import { activity, watchTask, type Task } from '$lib/ui.svelte';
	import { api } from '$lib/api';
	import { toast } from 'svelte-sonner';

	let tmdbLogo = $state(true); // the approved logo, while web/static holds it

	async function moveToTMDB() {
		const r = await api<{ task: Task }>('POST', '/series/to-tmdb');
		toast.info(r.task.label + ' started');
		watchTask(r.task);
	}
</script>

<h1 class="text-display-s font-semibold tracking-tight">About</h1>
<p class="mt-1 text-fg-muted">ratatosk {session.user?.version}: tracks movies and series, finds them on usenet, imports them. Licensed GPL-3.0.</p>

<h2 class="mt-8 mb-3 text-heading font-semibold">Data sources</h2>
<div class="grid max-w-3xl gap-4">
	<section class="rounded-xl border border-border bg-surface p-5">
		<div class="flex items-center gap-4">
			<a href="https://www.themoviedb.org" target="_blank" rel="noreferrer" class="shrink-0">
				{#if tmdbLogo}
					<img src="/attribution/tmdb.svg" alt="TMDB" class="h-5 w-auto" onerror={() => (tmdbLogo = false)} />
				{:else}
					<span class="text-heading font-semibold">TMDB</span>
				{/if}
			</a>
			<p class="text-body">
				Movie and series metadata.
				<span class="text-fg-muted">This product uses TMDB and the TMDB APIs but is not endorsed, certified, or otherwise approved by TMDB.</span>
			</p>
		</div>
	</section>
	<section class="rounded-xl border border-border bg-surface p-5">
		<div class="flex items-center gap-5">
			<!-- TheTVDB's attribution logos: dark lettering for the light theme, light for the dark -->
			<a href="https://thetvdb.com" target="_blank" rel="noreferrer" class="shrink-0">
				<img src="/attribution/tvdb.png" alt="TheTVDB" class="h-14 w-auto dark:hidden" />
				<img src="/attribution/tvdb-dark.png" alt="TheTVDB" class="hidden h-14 w-auto dark:block" />
			</a>
			<div>
				<h3 class="text-heading font-semibold">TheTVDB</h3>
				<p class="mt-1 text-body text-fg-muted">
					Series and episode information is provided by <a class="underline" href="https://thetvdb.com" target="_blank" rel="noreferrer">TheTVDB.com</a>.
					<a class="underline" href="https://thetvdb.com/subscribe" target="_blank" rel="noreferrer">Please consider supporting them</a>.
					{#if !session.user?.tvdb}<span class="block text-caption">Off: no API key.</span>{/if}
				</p>
			</div>
		</div>
		{#if isAdmin() && activity.tvdbLeft}
			<div class="mt-3 flex items-center gap-3 text-caption text-fg-muted">
				{activity.tvdbLeft} series still on TheTVDB, which is off.
				<Button size="sm" variant="secondary" onclick={moveToTMDB}>Move all to TMDB</Button>
			</div>
		{/if}
	</section>
	<section class="rounded-xl border border-border bg-surface p-5">
		<p class="text-body">
			Scoring rules from <a class="underline" href="https://trash-guides.info" target="_blank" rel="noreferrer">TRaSH Guides</a>. Release parsing ported from
			<a class="underline" href="https://sonarr.tv" target="_blank" rel="noreferrer">Sonarr</a> and
			<a class="underline" href="https://radarr.video" target="_blank" rel="noreferrer">Radarr</a> (GPL-3.0); scene names and numbering for TheTVDB series
			from <a class="underline" href="https://thexem.info" target="_blank" rel="noreferrer">TheXEM</a>.
		</p>
	</section>
</div>
