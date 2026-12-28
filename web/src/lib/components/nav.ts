import type { Component } from 'svelte';
import IconLibrary from '~icons/solar/library-linear';
import IconSeries from '~icons/solar/tv-linear';
import IconAnime from '~icons/solar/star-shine-linear';
import IconMovies from '~icons/solar/clapperboard-play-linear';
import IconQueue from '~icons/solar/download-square-linear';
import IconImport from '~icons/solar/inbox-in-linear';
import IconHistory from '~icons/solar/history-linear';
import IconBlocklist from '~icons/solar/forbidden-circle-linear';
import IconStatus from '~icons/solar/pulse-2-linear';
import IconConfig from '~icons/solar/settings-minimalistic-linear';
import IconProfiles from '~icons/solar/tuning-2-linear';
import IconIntegrations from '~icons/solar/plug-circle-linear';
import IconAbout from '~icons/solar/info-circle-linear';

type Page = { href: string; label: string; icon: Component; sub?: boolean }; // sub: indented under the page before

// heading: false for a section whose first page names it (Library)
export const sections: { title: string; heading?: boolean; pages: Page[] }[] = [
	{
		title: 'Library',
		heading: false,
		pages: [
			{ href: '/', label: 'Library', icon: IconLibrary },
			{ href: '/series', label: 'Series', icon: IconSeries, sub: true },
			{ href: '/anime', label: 'Anime', icon: IconAnime, sub: true },
			{ href: '/movies', label: 'Movies', icon: IconMovies, sub: true },
			{ href: '/import', label: 'Import', icon: IconImport }
		]
	},
	{
		title: 'Downloads',
		pages: [
			{ href: '/queue', label: 'Queue', icon: IconQueue },
			{ href: '/history', label: 'History', icon: IconHistory },
			{ href: '/blocklist', label: 'Blocklist', icon: IconBlocklist }
		]
	},
	{
		title: 'System',
		pages: [
			{ href: '/status', label: 'Status', icon: IconStatus },
			{ href: '/profiles', label: 'Profiles', icon: IconProfiles },
			{ href: '/integrations', label: 'Integrations', icon: IconIntegrations },
			{ href: '/config', label: 'Configuration', icon: IconConfig },
			{ href: '/about', label: 'About', icon: IconAbout }
		]
	}
];

export const pages = sections.flatMap((s) => s.pages);
