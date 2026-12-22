import adapter from '@sveltejs/adapter-static';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';

export default {
	preprocess: vitePreprocess(),
	kit: { adapter: adapter({ pages: 'dist/app', assets: 'dist/app', fallback: 'index.html' }) }
};
