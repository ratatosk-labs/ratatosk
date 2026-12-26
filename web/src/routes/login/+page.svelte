<script lang="ts">
	import { page } from '$app/state';
	import { goto, onNavigate } from '$app/navigation';
	import { onMount } from 'svelte';
	import { Button } from '@pocket-id/ui/button';
	import { Input } from '@pocket-id/ui/input';
	import { Label } from '@pocket-id/ui/label';
	import { session, backdrop, startSession } from '$lib/session.svelte';
	import { loadItems } from '$lib/items.svelte';
	import IconLogin from '~icons/solar/login-3-linear';
	import Logo from '$lib/components/Logo.svelte';
	import IconWarning from '~icons/solar/danger-triangle-linear';

	const next = $derived(page.url.searchParams.get('next') ?? '/');
	// oidc shows the SSO button, local a password form (with the setup code while no
	// admin exists), none needs no login at all
	let mode = $state<{ mode: 'oidc' | 'local' | 'none'; setup: boolean } | null>(null);
	let code = $state('');
	let password = $state('');
	let repeat = $state('');
	let formError = $state('');
	let busy = $state(false);

	onMount(async () => {
		const res = await fetch('/auth/mode');
		mode = res.ok ? await res.json() : { mode: 'oidc', setup: false };
		if (mode?.mode === 'none') goto(next, { replaceState: true });
	});

	// entering the signed-in app crossfades, so the card never gives way to an empty page
	const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.classList.contains('reduce-motion');
	onNavigate((nav) => {
		if (!session.user || !document.startViewTransition || reduced()) return;
		return new Promise((resolve) => {
			document.startViewTransition(async () => {
				resolve();
				await nav.complete;
			});
		});
	});

	// the card stays until the app has the session and, for up to 1.5s, the library to show
	async function enter() {
		const to = new URL(next, location.origin); // only back to this site, as the server's safeNext
		const path = to.origin === location.origin ? to.pathname + to.search + to.hash : '/';
		try {
			await startSession();
			await Promise.race([loadItems(), new Promise((r) => setTimeout(r, 1500))]);
			await goto(path, { replaceState: true });
		} catch {
			location.href = path;
		}
	}

	async function signIn(e: SubmitEvent) {
		e.preventDefault();
		formError = '';
		if (mode?.setup && password !== repeat) {
			formError = 'The passwords differ.';
			return;
		}
		busy = true;
		try {
			const res = await fetch('/auth/local', {
				method: 'POST',
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify({ code, password })
			});
			if (res.ok) {
				await enter();
				return;
			}
			formError = (await res.json().catch(() => null))?.error ?? 'Signing in did not work. Please try again.';
			formError = formError.charAt(0).toUpperCase() + formError.slice(1) + (formError.endsWith('.') ? '' : '.');
		} finally {
			busy = false;
		}
	}
	// set by the server when a sign-in went wrong (internal/auth loginError)
	const error = $derived.by(() => {
		const name = page.url.searchParams.get('name');
		switch (page.url.searchParams.get('error')) {
			case 'forbidden':
				return `${name ? name + ', your' : 'Your'} account has no access to ratatosk. Ask an admin to add you to a ratatosk group.`;
			case 'expired':
				return 'The sign-in took too long or was started elsewhere. Please try again.';
			case 'unavailable':
				return 'The sign-in service cannot be reached right now. Please try again in a moment.';
			case 'failed':
				return 'Signing in did not work. Please try again.';
			case null:
				return '';
			default:
				return 'Signing in did not work. Please try again.';
		}
	});
</script>

<!-- A box that fits its content: on the left with a background image (set in the layout) beside
     it, as in Pocket ID; centred without one. -->
<div class="flex min-h-dvh items-center p-4 sm:p-8 {backdrop() ? 'lg:p-16' : 'justify-center bg-canvas'}">
	<div class="w-full max-w-sm rounded-xl border border-border bg-surface p-8 shadow-lg sm:p-10">
		<div class="flex items-center gap-2">
			<Logo class="h-10 w-auto" />
			<span class="text-display-m font-semibold tracking-tight">ratatosk</span>
		</div>
		<h1 class="mt-8 text-display-s font-semibold tracking-tight">{mode?.setup ? 'Create the admin account' : 'Sign in'}</h1>
		{#if mode?.setup}<p class="mt-1 text-fg-muted">Enter the setup code from ratatosk’s log and choose a password.</p>{/if}
		{#if error || formError}
			<p role="alert" class="mt-6 flex gap-2 rounded-lg border border-border bg-fill-muted p-3 text-control">
				<IconWarning class="mt-0.5 size-4 shrink-0 text-warning-fg" />{formError || error}
			</p>
		{/if}
		{#if mode?.mode === 'oidc'}
			<Button class="mt-8 w-full" href={'/auth/login?next=' + encodeURIComponent(next)}>
				<IconLogin />
				{error ? 'Try again' : 'Continue with single sign-on'}
			</Button>
		{:else if mode?.mode === 'local'}
			<form class="mt-8 flex flex-col gap-4" onsubmit={signIn}>
				{#if mode.setup}
					<div class="flex flex-col gap-1.5">
						<Label for="code">Setup code</Label>
						<Input id="code" bind:value={code} autocomplete="off" spellcheck="false" class="font-mono" required />
					</div>
				{/if}
				<input type="text" name="username" value="admin" autocomplete="username" hidden />
				<div class="flex flex-col gap-1.5">
					<Label for="password">{mode.setup ? 'New password' : 'Admin password'}</Label>
					<Input id="password" type="password" bind:value={password} minlength={mode.setup ? 12 : undefined}
						autocomplete={mode.setup ? 'new-password' : 'current-password'} required />
				</div>
				{#if mode.setup}
					<div class="flex flex-col gap-1.5">
						<Label for="repeat">Repeat the password</Label>
						<Input id="repeat" type="password" bind:value={repeat} autocomplete="new-password" required />
					</div>
				{/if}
				<Button type="submit" class="mt-4 w-full" disabled={busy}>
					<IconLogin />
					{mode.setup ? 'Create and sign in' : 'Sign in'}
				</Button>
			</form>
		{/if}
	</div>
</div>
