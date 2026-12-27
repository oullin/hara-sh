#!/usr/bin/env node
// Optional T3 binary for a local Portless route when the CLI cannot resolve .local.
// Only forward the configured authority to loopback. TLS stays with the CLI.
import http from 'node:http';
import net from 'node:net';
import { spawn } from 'node:child_process';

export function localTarget(url: string | undefined) {
	return /^https:\/\/([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.local)\/?$/.exec(url ?? '')?.[1];
}

export function tunnel(host: string, port = 443) {
	const server = http.createServer((_, response) => response.writeHead(405).end());

	server.maxConnections = 32;
	server.on('connect', (request, client, head) => {
		if (request.url !== host + ':443') {
			client.end('HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n');

			return;
		}

		const upstream = net.connect(port, '127.0.0.1', () => {
			client.write('HTTP/1.1 200 Connection Established\r\n\r\n');
			if (head.length) {
				upstream.write(head);
			}

			client.pipe(upstream).pipe(client);
		});

		upstream.on('error', () => client.destroy());
		client.on('error', () => upstream.destroy());
		upstream.on('close', () => client.destroy());
		client.on('close', () => upstream.destroy());
	});

	return server;
}

function launch(env: NodeJS.ProcessEnv) {
	const child = spawn(
		'claude',
		process.argv.slice(2),
		{
			env,
			stdio: 'inherit',
		},
	);

	for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP'] as const) {
		process.on(signal, () => child.kill(signal));
	}

	child.once('error', (error) => {
		process.stderr.write(error.message + '\n');
		process.exit(1);
	});
	child.once('exit', (code, signal) => process.exit(code ?? (signal === 'SIGINT' ? 130 : 1)));
}

function main() {
	const host = localTarget(process.env.ANTHROPIC_BASE_URL);

	if (!host || process.argv.includes('--version')) {
		return launch(process.env);
	}

	if (process.env.HTTPS_PROXY || process.env.https_proxy) {
		throw new Error('An HTTPS proxy is already configured. Use the regular CLI binary instead.');
	}

	const server = tunnel(host);

	server.listen(0, '127.0.0.1', () => {
		const address = server.address();

		if (!address || typeof address === 'string') {
			throw new Error('Missing loopback port');
		}

		const bypass = [
			process.env.NO_PROXY,
			process.env.no_proxy,
			'localhost',
			'127.0.0.1',
			'::1',
			'anthropic.com',
			'claude.com',
			'claude.ai',
			'github.com',
			'githubusercontent.com',
			'npmjs.org',
			'googleapis.com',
			'sentry.io',
			'openai.com',
			'chatgpt.com',
			'ts.net',
		]
			.filter(Boolean)
			.join(',');

		launch(
			{
				...process.env,
				HTTPS_PROXY: 'http://127.0.0.1:' + address.port,
				NO_PROXY: bypass,
				no_proxy: bypass,
			},
		);
	});
}

if (import.meta.main) {
	main();
}
