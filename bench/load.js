// k6 script for the load experiment. run.sh sets CLIENTS and SECONDS.
import http from 'k6/http';
import { sleep } from 'k6';
import exec from 'k6/execution';

const api = 'http://api:8080';
const clients = Number(__ENV.CLIENTS);

export const options = {
    scenarios: {
        load: {
            executor: 'constant-vus',
            vus: clients,
            duration: `${__ENV.SECONDS}s`,
            // Lets the last calls finish, so the count matches the API log
            gracefulStop: '30s',
        },
    },
};

// One function per client, because parallel calls to one function fail in the original
export function setup() {
    const ids = [];
    for (let i = 0; i < clients; i++) {
        const response = http.post(`${api}/deploy`, JSON.stringify({ code: 'return 1' }), {
            headers: { 'Content-Type': 'application/json' },
            tags: { name: 'deploy' },
        });
        if (response.status !== 201) {
            throw new Error(`deploy returned ${response.status}`);
        }
        ids.push(response.json('function_id'));
    }
    return ids;
}

export default function (ids) {
    const id = ids[exec.vu.idInTest - 1];
    const response = http.post(`${api}/execute/${id}`, null, { tags: { name: 'execute' } });
    if (response.status === 503) {
        sleep(0.1);
    } else if (response.status === 200 && response.json('output') !== 1) {
        // Stops the whole run, because this call would be counted as a success
        exec.test.abort(`wrong output: ${response.body}`);
    }
}
