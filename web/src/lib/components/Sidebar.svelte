<script lang="ts">
	import Logo from '$lib/components/Logo.svelte';
	import { page } from '$app/state';
	import { Button } from '@pocket-id/ui/button';
	import { Spinner } from '@pocket-id/ui/spinner';
	import * as Popover from '@pocket-id/ui/popover';
	import { ago, libraries } from '$lib/api';
	import { session, isAdmin, pageOn, toggleBackground } from '$lib/session.svelte';
	import { ui, activity, showResults } from '$lib/ui.svelte';
	import { searches, light, progress } from '$lib/searches.svelte';
	import { sections } from './nav';
	import IconSearch from '~icons/solar/magnifer-linear';
	import IconLogout from '~icons/solar/logout-2-linear';
	import IconCheck from '~icons/solar/check-circle-linear';
	import IconDanger from '~icons/solar/danger-triangle-linear';
	import IconGallery from '~icons/solar/gallery-linear';
	import IconGalleryOff from '~icons/solar/gallery-remove-linear';
	import ThemeToggle from './ThemeToggle.svelte';

	let { version = '' }: { version?: string } = $props();
	const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl K';
	let activityOpen = $state(false); // closed when a search is opened from it

	const active = (href: string) =>
		(href === '/' ? page.url.pathname === '/' : page.url.pathname.startsWith(href)) ||
		(page.url.pathname.startsWith('/item') && libraries.find((l) => l.kind === ui.library)?.href === href);
	const running = $derived(
		activity.tasks.filter((t) => !t.finished).length + activity.jobs.length + searches.list.filter((s) => s.running).length
	);

	async function logout() {
		await fetch('/auth/logout', { method: 'POST' });
		location.href = '/login';
	}
</script>

<div class="flex h-full flex-col">
	<div class="flex items-center gap-2 px-3 pt-1 pb-4">
		<a href="/" class="flex items-center gap-1.5 text-title font-semibold tracking-tight"><Logo class="h-7 w-auto" />ratatosk</a>
		<Button variant="ghost" size="sm" class="ml-auto gap-1.5 px-2 text-fg-muted" aria-label="Search ({shortcut})" title="Search ({shortcut})"
			onclick={() => (ui.palette = true)}>
			<IconSearch />
			<!-- the keyboard shortcut, where there is a keyboard -->
			<kbd class="hidden font-mono text-mono-s text-fg-subtle md:inline">{shortcut}</kbd>
		</Button>
	</div>
	<nav class="flex-1 space-y-5 overflow-y-auto">
		{#each sections as s (s.title)}
			<div>
				{#if s.heading !== false}<div class="px-3 pb-1 text-caption font-medium text-fg-muted">{s.title}</div>{/if}
				{#each s.pages.filter((p) => pageOn(p.href)) as p (p.href)}
					<a
						href={p.href}
						onclick={() => (ui.nav = false)}
						class="flex items-center gap-2.5 rounded-sm py-1.5 pr-3 text-control transition-colors {p.sub ? 'pl-8' : 'pl-3'} {active(p.href)
							? 'bg-fill-selected text-fg'
							: 'text-fg hover:bg-fill-hover'}"
					>
						<p.icon class="size-4 text-fg-muted" />{p.label}
						{#if p.href === '/status' && activity.connections}
							<span class="ml-auto size-1.5 rounded-full {activity.connections === 'down' ? 'bg-danger-solid' : 'bg-warning-solid'}"
								title={activity.connections === 'down' ? 'A service does not answer' : activity.connections === 'disk' ? 'A disk is running low on space' : activity.connections === 'degraded' ? 'Metadata upstream failing: yggdrasil answers, but TMDB or TheTVDB does not' : 'A service is not set up: its secret is missing'}></span>
						{:else if p.href === '/status' && activity.outside}
							<span class="ml-auto size-1.5 rounded-full bg-warning-solid"
								title="{activity.outside} item{activity.outside === 1 ? ' is' : 's are'} outside the library roots"></span>
						{:else if p.href === '/status' && activity.groupsBehind}
							<span class="ml-auto size-1.5 rounded-full bg-warning-solid"
								title="{activity.groupsBehind} series follow{activity.groupsBehind === 1 ? 's' : ''} an episode order that lacks aired episodes"></span>
						{:else if p.href === '/import' && activity.unknown}
							<span class="ml-auto size-1.5 rounded-full bg-warning-solid"
								title="{activity.unknown} to import from the root folders"></span>
						{/if}
						{#if p.href === '/queue' && activity.queue.count}
							{@const q = activity.queue}
							<span class="ml-auto flex items-center gap-1.5 text-caption text-fg-muted"
								title={q.attention ? `${q.attention} need${q.attention === 1 ? 's' : ''} attention` : q.warnings ? `${q.warnings} with warnings` : ''}>
								{#if q.attention || q.warnings}<span class="size-1.5 rounded-full {q.attention ? 'bg-danger-solid' : 'bg-warning-solid'}"></span>{/if}
								{q.count}
							</span>
						{/if}
					</a>
				{/each}
			</div>
		{/each}
	</nav>

	<Popover.Root bind:open={activityOpen}>
		<Popover.Trigger class="mx-1 mb-2 flex items-center gap-2 rounded-sm px-2 py-1.5 text-left text-caption text-fg-muted hover:bg-fill-hover">
			{#if running}<Spinner class="size-3.5" /> {running} running{:else}<IconCheck class="size-3.5" /> Idle{/if}
		</Popover.Trigger>
		<!-- at most as tall as the room left on screen; the list scrolls on its own, never the page behind it -->
		<Popover.Content align="start" class="max-h-[min(32rem,calc(var(--bits-floating-available-height,100vh)-1rem))] w-80 gap-0 pr-1">
			<div class="mb-2 text-control font-medium">Activity</div>
			<div class="min-h-0 flex-1 overflow-y-auto overscroll-contain pr-2 [scrollbar-width:thin]">
			{#each searches.list as s (s.id)}
				<button class="flex w-full items-start gap-2 py-1 text-left text-caption hover:text-fg" onclick={() => ((activityOpen = false), (searches.open = s.id))}>
					<span class="mt-1 size-2 shrink-0 rounded-full {light(s)}"></span>
					<div class="min-w-0">
						<div class="truncate">Interactive search {s.label}</div>
						<div class="truncate text-fg-muted">{s.running ? progress(s) : s.failed ? s.error || 'failed' : s.count + ' releases'}</div>
					</div>
				</button>
			{/each}
			{#each activity.jobs as j (j)}
				<div class="flex items-center gap-2 py-1 text-caption"><Spinner class="size-3" /> {j} job</div>
			{/each}
			{#each activity.tasks.slice(0, 12) as t (t.id)}
				<div class="flex items-start gap-2 py-1 text-caption">
					{#if !t.finished}<Spinner class="mt-0.5 size-3 shrink-0" />
					{:else if t.error}<IconDanger class="mt-0.5 size-3 shrink-0 text-danger-fg" />
					{:else}<IconCheck class="mt-0.5 size-3 shrink-0 text-fg-muted" />{/if}
					<div class="min-w-0 flex-1">
						<div class="truncate">{t.label}</div>
						<div class="truncate text-fg-muted">{t.finished ? t.error || t.result : (t.total ? `${t.done ?? 0}/${t.total} · ` : '') + 'started ' + ago(t.started)} · {t.by}</div>
					</div>
					{#if t.finished && t.target && isAdmin()}
						<button class="shrink-0 text-fg-muted hover:text-fg hover:underline" onclick={() => ((activityOpen = false), showResults(t))}>Results</button>
					{/if}
				</div>
			{:else}
				{#if !activity.jobs.length && !searches.list.length}<p class="text-caption text-fg-muted">Nothing ran in the last hour.</p>{/if}
			{/each}
			</div>
		</Popover.Content>
	</Popover.Root>

	<div class="flex items-center gap-0.5 border-t border-border ps-3 pe-1 pt-2 text-caption text-fg-muted">
		<span class="me-auto min-w-0 truncate" title="ratatosk {version}">ratatosk {version}</span>
		{#if session.background}
			<Button variant="ghost" size="icon-sm" class="shrink-0" onclick={toggleBackground}
				aria-label={session.hideBackground ? 'Show the background image' : 'Hide the background image'}
				title={session.hideBackground ? 'Show background (this browser)' : 'Hide background (this browser)'}>
				{#if session.hideBackground}<IconGallery />{:else}<IconGalleryOff />{/if}
			</Button>
		{/if}
		<ThemeToggle />
	</div>
	<div class="flex items-center gap-2 px-3 pt-2">
		<span class="flex size-6 items-center justify-center rounded-full bg-fill-muted text-micro font-medium">{session.user?.name.slice(0, 1)}</span>
		<span class="truncate text-control">{session.user?.name}{session.user?.role === 'viewer' ? ' · viewer' : ''}</span>
		{#if session.user?.sub !== 'anonymous'}<Button variant="ghost" size="icon-sm" class="ml-auto" onclick={logout} aria-label="Sign out" title="Sign out"><IconLogout /></Button>{/if}
	</div>
</div>
