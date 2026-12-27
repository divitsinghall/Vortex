// Checks that scripts that use up the container's memory cannot stop the API.
// Called by e2e.sh. Typed arrays are outside the V8 heap, so only the container limit stops them.
import assert from 'node:assert/strict';

const api = 'http://localhost:8080';
const token = process.env.VORTEX_API_TOKEN || '';

function post(path, body) {
    return fetch(api + path, {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
    });
}

async function deploy(code) {
    const response = await post('/deploy', { code });
    assert.equal(response.status, 201);
    return (await response.json()).function_id;
}

// Runs one function several times at once and returns the statuses
async function statuses(id, calls) {
    const running = [];
    for (let i = 0; i < calls; i++) {
        running.push(post(`/execute/${id}`, {}));
    }
    const result = [];
    for (const response of await Promise.all(running)) {
        await response.arrayBuffer();
        result.push(response.status);
    }
    return result;
}

const largeOutput = await deploy('return "x".repeat(10000000);');
const fillMemory = await deploy('const a = []; while (true) a.push(new Uint8Array(16 * 1024 * 1024).fill(1));');
const slow = await deploy('await new Promise((resolve) => setTimeout(resolve, 3000)); return "done";');

// Large outputs make the API the largest process, which Linux would stop first by default
assert.deepEqual(await statuses(largeOutput, 10), Array(10).fill(200));
assert.deepEqual(await statuses(fillMemory, 10), Array(10).fill(500));
assert.equal((await fetch(`${api}/health`)).status, 200);
console.log('ok: the API survives 10 scripts that fill the memory');

const slowCall = post(`/execute/${slow}`, {});
assert.deepEqual(await statuses(fillMemory, 9), Array(9).fill(500));
assert.equal((await (await slowCall).json()).output, 'done');
console.log('ok: another call finishes while 9 scripts fill the memory');
