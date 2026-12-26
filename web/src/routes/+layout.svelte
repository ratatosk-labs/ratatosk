<script lang="ts">
	import '../app.css';
	import { page } from '$app/state';
	import { afterNavigate } from '$app/navigation';
	import { Toaster } from '@pocket-id/ui/sonner';
	import { Button } from '@pocket-id/ui/button';
	import * as Dialog from '@pocket-id/ui/dialog';
	import { Dialog as DialogPrimitive } from 'bits-ui';
	import { api } from '$lib/api';
	import { session, loadBackground, isAdmin, backdrop, startSession } from '$lib/session.svelte';
	import { ui, pollActivity, activity, watchTask, type Task } from '$lib/ui.svelte';
	import { toast } from 'svelte-sonner';
	import IconWarning from '~icons/solar/danger-triangle-linear';
	import Sidebar from '$lib/components/Sidebar.svelte';
	import Palette from '$lib/components/Palette.svelte';
	import AddDialog from '$lib/components/AddDialog.svelte';
	import InteractiveSearch from '$lib/components/InteractiveSearch.svelte';
	import Logo from '$lib/components/Logo.svelte';
	import SearchDock from '$lib/components/SearchDock.svelte';
	import IconMenu from '~icons/solar/hamburger-menu-linear';

	let { children } = $props();

	// moves every series on TheTVDB to TMDB in one task
	async function moveToTMDB() {
		const r = await api<{ task: Task }>('POST', '/series/to-tmdb');
		toast.info(r.task.label + ' started');
		watchTask(r.task);
	}
	const login = $derived(page.url.pathname === '/login');
	// the narrow-screen menu closes on any navigation (also from the Ctrl+K palette)
	afterNavigate(() => (ui.nav = false));

	$effect(() => {
		loadBackground();
	});
	// a phone browser pauses timers in the background: catch up on return
	const visible = () => document.visibilityState === 'visible' && session.user && pollActivity();
	// a fresh page load fades the app in; signing in crossfades from the login page instead
	let fadeIn = $state(false);
	$effect(() => {
		if (!login && !session.user) {
			fadeIn = true;
			startSession();
		}
	});
</script>

<svelte:document onvisibilitychange={visible} />
<Toaster />
{#if backdrop()}
	<div aria-hidden="true" class="fixed inset-0 -z-10 bg-cover bg-center" style="background-image: url({backdrop()})"></div>
{/if}
{#if login}
	{@render children()}
{:else if session.user}
	<!-- the page itself scrolls (not main), so keyboard scrolling and scroll restoration work -->
	<div class="flex min-h-dvh gap-2 p-2 {backdrop() ? '' : 'bg-canvas'} {fadeIn ? 'transition-opacity duration-(--dur-slow) starting:opacity-0' : ''}">
		<aside
			class="sticky top-2 hidden h-[calc(100dvh-1rem)] w-60 shrink-0 self-start rounded-xl border border-border p-2 lg:block {backdrop()
				? 'bg-sidebar/70 backdrop-blur-xl'
				: 'bg-sidebar'}"
		>
			<Sidebar version={session.user.version} />
		</aside>
		<main
			class="relative min-w-0 flex-1 overflow-clip rounded-xl border border-border {backdrop()
				? 'bg-sidebar/93 backdrop-blur-xl [--table-surface:transparent]'
				: 'bg-surface'}"
		>
			<div class="sticky top-0 z-10 flex items-center gap-2 border-b border-border bg-sidebar/90 px-4 py-2 backdrop-blur lg:hidden">
				<Button variant="ghost" size="icon-sm" aria-label="Menu" onclick={() => (ui.nav = true)}><IconMenu /></Button>
				<span class="flex items-center gap-1.5 font-semibold tracking-tight"><Logo class="h-5 w-auto" />ratatosk</span>
			</div>
			{#if activity.config}
				<div role="alert" class="flex gap-2 border-b border-border bg-fill-muted px-8 py-2 text-caption">
					<IconWarning class="mt-0.5 size-4 shrink-0 text-warning-fg" />
					<span class="whitespace-pre-line">{activity.config}</span>
				</div>
			{/if}
			{#if activity.tvdbLeft}
				<div role="alert" class="flex items-center gap-2 border-b border-border bg-fill-muted px-8 py-2 text-caption">
					<IconWarning class="size-4 shrink-0 text-warning-fg" />
					<span class="flex-1">
						TheTVDB is off (no API key), but {activity.tvdbLeft} series {activity.tvdbLeft === 1 ? 'is' : 'are'} on it: they keep their last metadata.
						Move them to TMDB here, or one by one from a series' menu.
					</span>
					<Button size="sm" variant="secondary" onclick={moveToTMDB}>Move all to TMDB</Button>
				</div>
			{/if}
			<div class="mx-auto max-w-7xl px-5 py-6 sm:px-8 sm:py-8">{@render children()}</div>
		</main>
	</div>
	<!-- narrow screens: the sidebar as a drawer from the left, as wide as on desktop (the UI
	     library's Sheet is a bottom sheet on phones and comes from the right) -->
	<DialogPrimitive.Root bind:open={ui.nav}>
		<DialogPrimitive.Portal>
			<Dialog.Overlay />
			<DialogPrimitive.Content
				class="fixed inset-y-2 start-2 z-(--z-overlay) w-60 max-w-[calc(100vw-4rem)] rounded-xl border border-border bg-sidebar p-2 shadow-overlay outline-none
					transition-transform duration-(--dur-base) data-closed:-translate-x-[calc(100%+1rem)] starting:-translate-x-[calc(100%+1rem)]"
			>
				<DialogPrimitive.Title class="sr-only">Menu</DialogPrimitive.Title>
				<Sidebar version={session.user.version} />
			</DialogPrimitive.Content>
		</DialogPrimitive.Portal>
	</DialogPrimitive.Root>
	<Palette />
	<AddDialog />
	{#if isAdmin()}
		<InteractiveSearch />
		<SearchDock />
	{/if}
{/if}
