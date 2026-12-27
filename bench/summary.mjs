// Calculates every summary number from the CSV files, prints the tables as Markdown
// and writes the same numbers to summary.csv.
// Usage: node summary.mjs <results folder> [experiment]
// With an experiment, it only prints which of its numbers differ between rounds.
import fs from 'node:fs';
import path from 'node:path';

const folder = process.argv[2];
const summaryRows = ['experiment,clients,version,round,metric,value'];
const warnings = [];
const only = process.argv[3];

function print(text) {
    if (only === undefined) {
        console.log(text);
    }
}

function readRows(name) {
    const file = path.join(folder, `${name}.csv`);
    if (!fs.existsSync(file)) {
        return [];
    }
    const lines = fs.readFileSync(file, 'utf8').trim().split('\n');
    const header = lines[0].split(',');
    const rows = [];
    for (const line of lines.slice(1)) {
        const fields = line.split(',');
        const row = {};
        for (let i = 0; i < header.length; i++) {
            row[header[i]] = fields[i];
        }
        rows.push(row);
    }
    return rows;
}

function unique(rows, column) {
    return [...new Set(rows.map((row) => row[column]))];
}

// groups is a list of [value, count]. Returns the smallest value that at least
// p percent of all values do not exceed (nearest rank).
function percentile(groups, p) {
    const sorted = [...groups].sort((a, b) => a[0] - b[0]);
    let total = 0;
    for (const [, count] of sorted) {
        total += count;
    }
    const rank = Math.ceil((p / 100) * total);
    let seen = 0;
    for (const [value, count] of sorted) {
        seen += count;
        if (seen >= rank) {
            return value;
        }
    }
    return NaN;
}

function format(name, value) {
    if (Number.isNaN(value)) {
        return 'none';
    }
    if (name.includes('%') || name.includes('ms') || name.includes('per second')) {
        return value.toFixed(2);
    }
    return String(value);
}

// Metrics of the timer experiments
function timerMetrics(rows) {
    const times = [];
    let failed = 0;
    for (const row of rows) {
        if (row.ok === 'true') {
            times.push([Number(row.us) / 1000, 1]);
        } else {
            failed++;
        }
    }
    return {
        runs: rows.length,
        failed,
        'p50 ms': percentile(times, 50),
        'p95 ms': percentile(times, 95),
    };
}

function parallelMetrics(rows) {
    let ok = 0;
    let busy = 0;
    let wrong = 0;
    for (const row of rows) {
        if (row.ok === 'true') {
            ok++;
        } else if (row.status === '503') {
            busy++;
        } else if (row.status === '200') {
            wrong++;
        }
    }
    // Includes the wrong outputs
    const failed = rows.length - ok - busy;
    return {
        calls: rows.length,
        ok,
        failed,
        'of these 200 with wrong output': wrong,
        'busy (503)': busy,
        'failed %': (100 * failed) / rows.length,
        '503 %': (100 * busy) / rows.length,
    };
}

function logMetrics(rows) {
    let printed = 0;
    let delivered = 0;
    let complete = 0;
    let fewest = Infinity;
    for (const row of rows) {
        printed += Number(row.printed);
        delivered += Number(row.delivered);
        fewest = Math.min(fewest, Number(row.delivered));
        if (row.delivered === row.printed) {
            complete++;
        }
    }
    return {
        runs: rows.length,
        'lines printed': printed,
        'lines delivered': delivered,
        'delivered %': (100 * delivered) / printed,
        'fewest in a run': fewest,
        'complete runs': complete,
    };
}

function loadMetrics(rows) {
    const times = [];
    let total = 0;
    let ok = 0;
    let busy = 0;
    for (const row of rows) {
        const count = Number(row.count);
        total += count;
        if (row.status === '200') {
            ok += count;
            times.push([Number(row.ms), count]);
        } else if (row.status === '503') {
            busy += count;
        }
    }
    const seconds = Number(rows[0].seconds) * unique(rows, 'round').length;
    const other = total - ok - busy;
    return {
        requests: total,
        ok,
        'ok per second': ok / seconds,
        'p50 ms': percentile(times, 50),
        'p95 ms': percentile(times, 95),
        '503 %': (100 * busy) / total,
        'other errors': other,
        'other errors %': (100 * other) / total,
    };
}

// Prints one row per version and round, then one for all rounds together.
// checked lists the metrics that are compared between rounds.
function report(experiment, title, rows, calculate, checked, clients) {
    print(`\n### ${title}\n`);
    if (rows.length === 0) {
        print('No data');
        return;
    }
    let headerPrinted = false;

    for (const version of unique(rows, 'version')) {
        const versionRows = rows.filter((row) => row.version === version);
        const perRound = [];
        const rounds = unique(versionRows, 'round');
        for (const round of [...rounds, 'all']) {
            let selected = versionRows;
            if (round !== 'all') {
                selected = versionRows.filter((row) => row.round === round);
            }
            const metrics = calculate(selected);
            if (round !== 'all') {
                perRound.push(metrics);
            }

            const names = Object.keys(metrics);
            if (!headerPrinted) {
                print(`| version | round | ${names.join(' | ')} |`);
                print(`|---|---|${'---:|'.repeat(names.length)}`);
                headerPrinted = true;
            }
            const cells = [];
            for (const name of names) {
                const text = format(name, metrics[name]);
                cells.push(text);
                summaryRows.push([experiment, clients, version, round, name, text].join(','));
            }
            print(`| ${version} | ${round} | ${cells.join(' | ')} |`);
        }

        for (const name of checked) {
            const values = perRound.map((metrics) => metrics[name]);
            const lowest = Math.min(...values);
            const highest = Math.max(...values);
            if (highest > lowest * 1.1) {
                const texts = values.map((value) => format(name, value));
                warnings.push({
                    experiment,
                    text: `${title}, ${version}: ${name} is ${texts.join(', ')} in the rounds`,
                });
            }
        }
    }
}

// Compares the statuses that the clients saw with the request log of the API
function checkApiLog(experiment, rows, countOf) {
    if (rows.length === 0) {
        print(`- ${experiment}: no data`);
        return;
    }
    const seen = new Map();
    for (const row of rows) {
        const key = [row.round, row.version, row.clients || '', row.status].join(' ');
        seen.set(key, (seen.get(key) || 0) + countOf(row));
    }
    const logged = new Map();
    for (const row of readRows('api_log')) {
        if (row.experiment !== experiment) {
            continue;
        }
        let clients = '';
        if (experiment === 'load') {
            clients = row.clients;
        }
        logged.set([row.round, row.version, clients, row.status].join(' '), Number(row.count));
    }

    let differences = 0;
    for (const key of new Set([...seen.keys(), ...logged.keys()])) {
        if (seen.get(key) !== logged.get(key)) {
            differences++;
            print(`- ${experiment}, ${key}: client ${seen.get(key)}, API log ${logged.get(key)}`);
        }
    }
    print(`- ${experiment}: ${seen.size} counts compared, ${differences} different`);
}

const coldstart = readRows('coldstart');
const parallel = readRows('parallel');
const logs = readRows('logs');
const load = readRows('load');
const loops = readRows('loops');

report('coldstart', 'A. Cold start', coldstart, timerMetrics, ['p50 ms', 'p95 ms'], 1);
report('parallel', 'B. Parallel calls to one function', parallel, parallelMetrics, ['failed %', '503 %'], 10);
report('logs', 'C. Live log lines', logs, logMetrics, ['delivered %'], 1);
for (const clients of ['10', '50', '100']) {
    const rows = load.filter((row) => row.clients === clients);
    const checked = ['ok per second', 'p50 ms', 'p95 ms', '503 %', 'other errors %'];
    report('load', `D. Load with ${clients} clients`, rows, loadMetrics, checked, clients);
}
report('loops', 'E. Loop unrolling (current has it off)', loops, timerMetrics, ['p50 ms', 'p95 ms'], 1);

// Prints how much a metric changed from one version to another, over all rounds
function change(experiment, rows, calculate, metric, from, to, clients) {
    const before = rows.filter((row) => row.version === from);
    const after = rows.filter((row) => row.version === to);
    if (before.length === 0 || after.length === 0) {
        return;
    }
    const percent = 100 * (calculate(after)[metric] / calculate(before)[metric] - 1);
    const name = `${metric} change % from ${from}`;
    print(`| ${experiment} | ${clients} | ${metric} | ${from} | ${to} | ${percent.toFixed(1)}% |`);
    summaryRows.push([experiment, clients, to, 'all', name, percent.toFixed(1)].join(','));
}

print('\n### Changes\n');
print('| experiment | clients | metric | from | to | change |');
print('|---|---:|---|---|---|---:|');
change('coldstart', coldstart, timerMetrics, 'p50 ms', 'before-snapshot', 'after-snapshot', 1);
change('coldstart', coldstart, timerMetrics, 'p50 ms', 'original', 'current', 1);
for (const clients of ['10', '50', '100']) {
    const rows = load.filter((row) => row.clients === clients);
    change('load', rows, loadMetrics, 'ok per second', 'original', 'current', clients);
}
change('loops', loops, timerMetrics, 'p50 ms', 'unrolling-on', 'current', 1);

print('\n### Client counts compared with the API log\n');
checkApiLog('parallel', parallel, () => 1);
checkApiLog('logs', logs, () => 1);
checkApiLog('load', load, (row) => Number(row.count));

print('\n### Rounds that differ by more than 10%\n');
if (warnings.length === 0) {
    print('- none');
}
for (const warning of warnings) {
    print(`- ${warning.text}`);
    if (warning.experiment === only) {
        console.log(warning.text);
    }
}

if (only === undefined) {
    fs.writeFileSync(path.join(folder, 'summary.csv'), summaryRows.join('\n') + '\n');
}
