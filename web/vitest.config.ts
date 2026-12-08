import vue from '@vitejs/plugin-vue';
import { fileURLToPath, URL } from 'node:url';
import { configDefaults, defineConfig } from 'vitest/config';

export default defineConfig({
	plugins: [vue()],
	resolve: {
		alias: {
			'@': fileURLToPath(new URL('./src', import.meta.url)),
			'@docs': fileURLToPath(new URL('./docs', import.meta.url)),
			'@test': fileURLToPath(new URL('./test', import.meta.url)),
			'@worker': fileURLToPath(new URL('./worker', import.meta.url)),
		},
	},
	test: {
		coverage: {
			// shadcn-vue components under ui/ are vendored; main.ts only mounts the app.
			exclude: ['src/components/ui/**', 'src/main.ts'],
			include: ['src/**/*.{ts,vue}', 'worker/**/*.ts'],
			provider: 'v8',
			reporter: ['text', 'json-summary'],
			thresholds: { 100: true },
		},
		environment: 'jsdom',
		// Force a full rerun when the lockfile or a docs page changes, alongside Vitest's defaults:
		// `--changed` cannot trace the pages that worker/docs.ts loads through import.meta.glob.
		forceRerunTriggers: [...configDefaults.forceRerunTriggers, '**/package-lock.json', '**/docs/*.md'],
		include: ['test/**/*.test.ts'],
		restoreMocks: true,
	},
});
