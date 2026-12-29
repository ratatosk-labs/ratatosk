import { api, libraries, type User } from './api';
import { pollActivity } from './ui.svelte';
import { loadSearches } from './searches.svelte';
import { startEvents } from './events.svelte';

export const session = $state<{ user: User | null; background: string; hideBackground: boolean }>({
	user: null,
	// the last known background, so a fresh page lays out with it at once (loadBackground checks it)
	background: stored('backgroundURL')?.startsWith('/ui/background?v=') ? stored('backgroundURL')! : '',
	hideBackground: stored('background') === 'off'
});

function stored(key: string) {
	try {
		return localStorage.getItem(key);
	} catch {
		return null;
	}
}

/** The background shown behind the app and the login page: the uploaded one, unless this browser hides it. */
export const backdrop = () => (session.hideBackground ? '' : session.background);

/** Hides or shows the background image in this browser only; the upload stays for everyone else. */
export function toggleBackground() {
	session.hideBackground = !session.hideBackground;
	try {
		localStorage.setItem('background', session.hideBackground ? 'off' : 'on');
	} catch {}
}

export const isAdmin = () => session.user?.role === 'admin';

/** Loads who is signed in and starts what the app keeps current while it is open. */
export async function startSession() {
	session.user = await api<User>('GET', '/me');
	pollActivity();
	startEvents();
	if (isAdmin()) loadSearches();
}

/** Sets background to the uploaded image's URL ('' when none), versioned so a new upload shows at once. */
export async function loadBackground() {
	const res = await fetch('/ui/background', { method: 'HEAD', cache: 'no-store' });
	session.background = res.ok ? '/ui/background?v=' + encodeURIComponent(res.headers.get('last-modified') ?? Date.now()) : '';
	try {
		localStorage.setItem('backgroundURL', session.background);
	} catch {}
}

/** The libraries that are on (have a root folder): the others are hidden and cannot be added to. */
export const librariesOn = () => libraries.filter((l) => session.user?.libraries?.includes(l.kind) ?? true);

/** Whether ratatosk searches and downloads: without indexers and clients it manages the library only. */
export const searching = () => session.user?.downloads ?? true;

/** Whether a page is shown: a library's page only while that library is on, the download pages only while searching. */
export const pageOn = (href: string) =>
	(!libraries.some((l) => l.href === href) || librariesOn().some((l) => l.href === href)) && (searching() || !['/queue', '/blocklist'].includes(href)) &&
	(isAdmin() || href !== '/integrations');
