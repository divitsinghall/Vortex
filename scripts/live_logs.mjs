// Checks that a log line arrives over the WebSocket while the function is still running.
// Called by e2e.sh. Needs Node 22, which has a built-in WebSocket.
import assert from 'node:assert/strict';

const api = 'http://localhost:8080';
const token = process.env.VORTEX_API_TOKEN || '';

async function post(path, body) {
    const response = await fetch(api + path, {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
    });
    assert.ok(response.ok, `POST ${path} returned ${response.status}`);
    return response.json();
}

// The first wait gives the API time to subscribe to Redis.
// The second keeps the function running after the line is logged.
const code = `
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
await wait(1000);
console.log("live line");
await wait(1500);
return "done";
`;

const { function_id: id } = await post('/deploy', { code });
const { ticket } = await post(`/ws-ticket/${id}`, {});
let address = `ws://localhost:8080/ws/${id}`;
if (token) {
    assert.ok(ticket, 'no ticket was returned although a token is set');
    address += `?ticket=${ticket}`;
}

const socket = new WebSocket(address);
const lines = [];
let running = false;
socket.onmessage = (event) => {
    lines.push({ message: JSON.parse(event.data).message, live: running });
};
await new Promise((resolve, reject) => {
    socket.onopen = resolve;
    socket.onerror = () => reject(new Error('the WebSocket did not open'));
});

running = true;
const result = await post(`/execute/${id}`, {});
running = false;
socket.close();

assert.equal(result.output, 'done');
assert.deepEqual(lines, [{ message: 'live line', live: true }]);
console.log('ok: a log line arrives while the function is running');
