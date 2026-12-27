// Run with: npm test
import test, { after, before, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { checkHealth, forwardPost, notFound } from './apiProxy.ts';

const ID = 'a1b2c3d4-e5f6-4890-abcd-ef1234567890';
const ONE_MB = 1024 * 1024;

// A stand-in for the Go API that records requests and gives a set answer
let received = [];
let answer = {};
const api = http.createServer((request, response) => {
    let size = 0;
    request.on('data', (chunk) => { size += chunk.length; });
    request.on('end', () => {
        received.push({ method: request.method, url: request.url, headers: request.headers, size });
        response.writeHead(answer.status, { 'Content-Type': 'application/json' });
        response.end(answer.body);
    });
});

before(async () => {
    await new Promise((resolve) => api.listen(0, '127.0.0.1', resolve));
});
after(() => api.close());
beforeEach(() => {
    received = [];
    answer = { status: 200, body: '{}' };
    process.env.VORTEX_API_URL = `http://127.0.0.1:${api.address().port}`;
    process.env.VORTEX_API_TOKEN = 'secret-token';
    delete process.env.VORTEX_ALLOWED_ORIGINS;
});

function post(path, { body = '{}', headers = {} } = {}) {
    return forwardPost(new Request(`http://localhost:3000${path}`, {
        method: 'POST',
        headers: { Origin: 'http://localhost:3000', 'Content-Type': 'application/json', ...headers },
        body,
    }));
}

test('the three dashboard calls are forwarded with the token', async () => {
    for (const path of ['/deploy', `/execute/${ID}`, `/ws-ticket/${ID}`]) {
        const response = await post(`/api${path}`);
        assert.equal(response.status, 200);
        assert.equal(received.at(-1).url, path);
        assert.equal(received.at(-1).method, 'POST');
        assert.equal(received.at(-1).headers.authorization, 'Bearer secret-token');
    }
});

test('no token is sent when none is set', async () => {
    delete process.env.VORTEX_API_TOKEN;
    await post('/api/deploy');
    assert.equal(received[0].headers.authorization, undefined);
});

test('other paths get 404 and are not forwarded', async () => {
    const paths = [
        '/api/health',
        '/api/deploy/',
        '/api/execute',
        '/api/execute/abc',
        `/api/execute/${ID}/more`,
        `/api/execute/..%2F${ID}`,
        '/api/execute/../health',
        `/api/ws/${ID}`,
        '/api//evil.example/deploy',
        '/api/@evil.example/deploy',
    ];
    for (const path of paths) {
        const response = await post(path);
        assert.equal(response.status, 404, path);
    }
    assert.equal((await notFound()).status, 404);
    assert.equal(received.length, 0);
});

test('the query is not forwarded', async () => {
    await post('/api/deploy?next=http://evil.example');
    assert.equal(received[0].url, '/deploy');
});

test('requests from another origin get 403', async () => {
    const origins = ['http://evil.example', 'http://localhost:4000', 'https://localhost:3000', 'null', ''];
    for (const origin of origins) {
        const response = await post('/api/deploy', { headers: { Origin: origin } });
        assert.equal(response.status, 403, origin);
    }
    assert.equal(received.length, 0);
});

test('a missing origin gets 403', async () => {
    const response = await forwardPost(new Request('http://localhost:3000/api/deploy', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}',
    }));
    assert.equal(response.status, 403);
    assert.equal(received.length, 0);
});

test('a matching Host header does not make an origin trusted', async () => {
    const response = await post('/api/deploy', {
        headers: { Origin: 'http://evil.example:3000', Host: 'evil.example:3000' },
    });
    assert.equal(response.status, 403);
});

test('the allowed origins can be configured', async () => {
    process.env.VORTEX_ALLOWED_ORIGINS = 'http://a.example, http://b.example';
    const allowed = await post('/api/deploy', { headers: { Origin: 'http://b.example' } });
    assert.equal(allowed.status, 200);
    const refused = await post('/api/deploy');
    assert.equal(refused.status, 403);
});

test('other content types get 403', async () => {
    for (const type of ['text/plain', 'application/x-www-form-urlencoded', 'text/plain; application/json', '']) {
        const response = await post('/api/deploy', { headers: { 'Content-Type': type } });
        assert.equal(response.status, 403, type);
    }
    assert.equal(received.length, 0);
    const response = await post('/api/deploy', { headers: { 'Content-Type': 'application/json; charset=utf-8' } });
    assert.equal(response.status, 200);
});

test('a body over 1 MB gets 413 and is not forwarded', async () => {
    const tooLarge = await post('/api/deploy', { body: 'a'.repeat(ONE_MB + 1) });
    assert.equal(tooLarge.status, 413);
    assert.equal(received.length, 0);

    const largest = await post('/api/deploy', { body: 'a'.repeat(ONE_MB) });
    assert.equal(largest.status, 200);
    assert.equal(received[0].size, ONE_MB);
});

test('status codes and bodies from the API are passed on unchanged', async () => {
    for (const status of [201, 400, 401, 404, 413, 422, 500, 503, 504]) {
        answer = { status, body: `{"error":"e","message":"from the API ${status}"}` };
        const response = await post('/api/deploy');
        assert.equal(response.status, status);
        assert.equal(await response.text(), answer.body);
    }
});

test('a malformed token or an unreachable API gives 502 without the token', async () => {
    process.env.VORTEX_API_TOKEN = 'secret\ntoken';
    const malformed = await post('/api/deploy');
    assert.equal(malformed.status, 502);
    assert.doesNotMatch(await malformed.text(), /secret/);

    process.env.VORTEX_API_TOKEN = 'secret-token';
    process.env.VORTEX_API_URL = 'http://127.0.0.1:1';
    const unreachable = await post('/api/deploy');
    assert.equal(unreachable.status, 502);
    assert.doesNotMatch(await unreachable.text(), /secret/);
});

function get(path) {
    return checkHealth(new Request(`http://localhost:3000${path}`));
}

test('the health check is forwarded without the token', async () => {
    const response = await get('/api/health');
    assert.equal(response.status, 200);
    assert.equal(received.length, 1);
    assert.equal(received[0].method, 'GET');
    assert.equal(received[0].url, '/health');
    assert.equal(received[0].headers.authorization, undefined);
});

test('an unhealthy or unreachable API gives 502', async () => {
    answer = { status: 500, body: '{}' };
    assert.equal((await get('/api/health')).status, 502);

    process.env.VORTEX_API_URL = 'http://127.0.0.1:1';
    assert.equal((await get('/api/health')).status, 502);
});

test('other GET paths get 404 and are not forwarded', async () => {
    for (const path of ['/api/deploy', '/api/health/', '/api/health/more', `/api/execute/${ID}`]) {
        assert.equal((await get(path)).status, 404, path);
    }
    assert.equal(received.length, 0);
});
