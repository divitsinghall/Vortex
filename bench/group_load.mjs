// Groups the raw k6 output into rows of status,ms,count
// Usage: node group_load.mjs <raw.csv.gz>
// The raw file has several rows per request, which is too large to commit.
// Times are rounded to 0.1 ms.
import fs from 'node:fs';
import readline from 'node:readline';
import zlib from 'node:zlib';

const file = fs.createReadStream(process.argv[2]).pipe(zlib.createGunzip());
const lines = readline.createInterface({ input: file });

let header = null;
const groups = new Map();
for await (const line of lines) {
    const fields = line.split(',');
    if (header === null) {
        header = fields;
        continue;
    }
    if (fields[0] !== 'http_req_duration') {
        continue;
    }
    // A comma inside a field would shift the columns
    if (fields.length !== header.length) {
        throw new Error(`unexpected row: ${line}`);
    }
    if (fields[header.indexOf('name')] !== 'execute') {
        continue;
    }

    const status = fields[header.indexOf('status')];
    const ms = Number(fields[header.indexOf('metric_value')]).toFixed(1);
    const key = `${status},${ms}`;
    groups.set(key, (groups.get(key) || 0) + 1);
}

for (const [key, count] of groups) {
    console.log(`${key},${count}`);
}
