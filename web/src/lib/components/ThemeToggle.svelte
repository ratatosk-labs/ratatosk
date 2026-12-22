<script lang="ts">
	import { Button } from '@pocket-id/ui/button';
	import IconSun from '~icons/solar/sun-2-linear';
	import IconMoon from '~icons/solar/moon-linear';

	// app.html sets the class before paint: the saved choice, else the system's
	let dark = $state(document.documentElement.classList.contains('dark'));

	function toggle() {
		dark = !dark;
		document.documentElement.classList.toggle('dark', dark);
		try {
			localStorage.setItem('theme', dark ? 'dark' : 'light');
		} catch {}
	}
</script>

<Button variant="ghost" size="icon-sm" class="shrink-0" onclick={toggle} aria-label={dark ? 'Use the light theme' : 'Use the dark theme'} title={dark ? 'Light theme' : 'Dark theme'}>
	{#if dark}<IconSun />{:else}<IconMoon />{/if}
</Button>
