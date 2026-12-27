// Vortex Runtime Bootstrap JavaScript
// This file is embedded into the V8 snapshot at compile time.

// Saved here because worker.rs deletes the Deno global before user code runs
const core = Deno.core;
const ops = core.ops;

// Polyfill console object to capture logs via our custom op
globalThis.console = {
    log: (...args) => {
        const message = args.map(arg => {
            if (arg === null) return 'null';
            if (arg === undefined) return 'undefined';
            if (typeof arg === 'object') {
                try {
                    return JSON.stringify(arg);
                } catch (e) {
                    return String(arg);
                }
            }
            return String(arg);
        }).join(' ');
        ops.op_log(message);
    },
    error: (...args) => {
        globalThis.console.log('[ERROR]', ...args);
    },
    warn: (...args) => {
        globalThis.console.log('[WARN]', ...args);
    },
    info: (...args) => {
        globalThis.console.log('[INFO]', ...args);
    },
    debug: (...args) => {
        globalThis.console.log('[DEBUG]', ...args);
    }
};

// Global vortex object for future API extensions
globalThis.vortex = {
    version: '0.1.0',
    platform: 'vortex-runtime',
};

let nextTimerId = 0;

// Maps a timer id to the promise of its current sleep. Clearing a timer removes its id.
const activeTimers = new Map();

function sleep(id, delay) {
    const promise = ops.op_sleep(BigInt(Math.max(0, delay)));
    activeTimers.set(id, promise);
    return promise;
}

async function runTimeout(id, callback, delay) {
    await sleep(id, delay);

    // The timer may have been cleared during the sleep
    if (activeTimers.has(id)) {
        activeTimers.delete(id);
        if (typeof callback === 'function') {
            callback();
        }
    }
}

async function runInterval(id, callback, delay) {
    await sleep(id, delay);
    while (activeTimers.has(id)) {
        if (typeof callback === 'function') {
            callback();
        }

        // The callback may have cleared its own interval
        if (activeTimers.has(id)) {
            await sleep(id, delay);
        }
    }
}

function clearTimer(id) {
    if (activeTimers.has(id)) {
        // The sleep itself cannot be stopped, so tell the event loop not to wait for it
        core.unrefOpPromise(activeTimers.get(id));
        activeTimers.delete(id);
    }
}

globalThis.setTimeout = (callback, delay = 0) => {
    const id = ++nextTimerId;
    runTimeout(id, callback, delay);
    return id;
};

globalThis.setInterval = (callback, delay = 0) => {
    const id = ++nextTimerId;
    runInterval(id, callback, delay);
    return id;
};

globalThis.clearTimeout = clearTimer;
globalThis.clearInterval = clearTimer;
