// Client for the parallel calls and live logs experiments. Prints CSV rows.
// Usage: node client.mjs parallel <calls> <calls at a time>
//        node client.mjs logs <runs>
// Needs Node 22, which has a built-in WebSocket.
import net from 'node:net';

const api = 'http://api:8080';
const linesPerRun = 100;

async function deploy(code) {
    const response = await fetch(`${api}/deploy`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ code }),
    });
    if (response.status !== 201) {
        throw new Error(`deploy returned ${response.status}`);
    }
    const body = await response.json();
    return body.function_id;
}

async function execute(id) {
    const response = await fetch(`${api}/execute/${id}`, { method: 'POST' });
    const body = await response.json();
    return { status: response.status, body };
}

function wait(ms) {
    return new Promise((resolve) => setTimeout(resolve, ms));
}

// Row: call,status,ok,ms
async function parallel(calls, atATime) {
    const id = await deploy('return 1');
    const rows = [];
    let next = 1;

    async function worker() {
        while (next <= calls) {
            const call = next;
            next++;
            const start = performance.now();
            const { status, body } = await execute(id);
            const ms = performance.now() - start;
            const ok = status === 200 && body.output === 1;
            rows.push(`${call},${status},${ok},${ms.toFixed(3)}`);
        }
    }

    const workers = [];
    for (let i = 0; i < atATime; i++) {
        workers.push(worker());
    }
    await Promise.all(workers);
    console.log(rows.join('\n'));
}

// Asks Redis how many clients listen to a channel
function countSubscribers(channel) {
    return new Promise((resolve, reject) => {
        const socket = net.connect(6379, 'redis');
        socket.on('error', reject);
        socket.on('connect', () => socket.write(`PUBSUB NUMSUB ${channel}\r\n`));
        socket.on('data', (data) => {
            // The number is the last line of the reply, for example ":1"
            const lines = data.toString().trim().split('\r\n');
            socket.end();
            resolve(Number(lines[lines.length - 1].slice(1)));
        });
    });
}

async function waitForSubscriber(id) {
    for (let i = 0; i < 200; i++) {
        if ((await countSubscribers(`logs:${id}`)) === 1) {
            return;
        }
        await wait(10);
    }
    throw new Error('the API did not subscribe to Redis');
}

// Row: run,status,lines printed,lines in the response,lines delivered live
async function logs(runs) {
    const code = `for (let i = 1; i <= ${linesPerRun}; i++) console.log("line " + i); return 1;`;

    for (let run = 1; run <= runs; run++) {
        // A new function each time, so a late line cannot be counted in the next run
        const id = await deploy(code);
        const delivered = new Set();
        const socket = new WebSocket(`ws://api:8080/ws/${id}`);
        socket.onmessage = (event) => delivered.add(JSON.parse(event.data).message);
        await new Promise((resolve, reject) => {
            socket.onopen = resolve;
            socket.onerror = () => reject(new Error('the WebSocket did not open'));
        });
        await waitForSubscriber(id);

        const { status, body } = await execute(id);
        let returned = 0;
        if (Array.isArray(body.logs)) {
            returned = body.logs.length;
        }

        // Lines that were already published may still be on their way
        await wait(1000);
        socket.close();
        console.log(`${run},${status},${linesPerRun},${returned},${delivered.size}`);
    }
}

const [mode, count, atATime] = process.argv.slice(2);
if (mode === 'parallel') {
    await parallel(Number(count), Number(atATime));
} else if (mode === 'logs') {
    await logs(Number(count));
} else {
    throw new Error(`unknown mode ${mode}`);
}
