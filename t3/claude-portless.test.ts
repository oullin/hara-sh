import assert from 'node:assert/strict';
import { once } from 'node:events';
import http from 'node:http';
import net from 'node:net';
import { test, type TestContext } from 'node:test';
import { localTarget, tunnel } from './claude-portless.ts';

test('only local HTTPS origins on the Portless port opt in', () => {
	assert.equal(localTarget('https://hara-laptop.local/'), 'hara-laptop.local');

	for (const url of [undefined, 'http://localhost:8317', 'https://example.com', 'https://a.local:8443', 'https://a.local/path', 'https://a.local.example.com', 'https://user@a.local']) {
		assert.equal(localTarget(url), undefined);
	}
});

async function listen(t: TestContext, server: net.Server) {
	server.listen(0, '127.0.0.1');

	await once(server, 'listening');

	t.after(() => {
		server.close();
	});

	const address = server.address();

	assert(address && typeof address !== 'string');

	return address.port;
}

test(
	'CONNECT relays bytes only for the selected hostname and port',
	{ timeout: 5000 },
	async (t) => {
		const echo = net.createServer((socket) => socket.pipe(socket));

		const port = await listen(t, tunnel('hara-laptop.local', await listen(t, echo)));

		for (const path of ['hara.local:443', 'hara-laptop.local:8317', 'hara-laptop.local:443']) {
			const request = http.request({
				host: '127.0.0.1',
				method: 'CONNECT',
				path,
				port,
			});

			request.end();

			const [response, socket] = await once(request, 'connect');

			t.after(() => {
				socket.destroy();
			});
			if (path !== 'hara-laptop.local:443') {
				assert.equal(response.statusCode, 403);
				continue;
			}

			assert.equal(response.statusCode, 200);
			socket.write('ping');

			const [data] = await once(socket, 'data');

			assert.equal(data.toString(), 'ping');
		}
	},
);
