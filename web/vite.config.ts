import { sveltekit } from '@sveltejs/kit/vite';
import tailwindcss from '@tailwindcss/vite';
import Icons from 'unplugin-icons/vite';
import { defineConfig } from 'vite';

// `pnpm dev` proxies the API to a running ratatosk (just dev).
const backend = 'http://127.0.0.1:8080';

export default defineConfig({
	plugins: [tailwindcss(), sveltekit(), Icons({ compiler: 'svelte' })],
	server: { proxy: { '/api': backend, '/auth': backend, '/ui': backend } }
});
