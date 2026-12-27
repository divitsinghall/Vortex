// Vortex Runtime Bootstrap JavaScript
// This file is embedded into the V8 snapshot at compile time.

// Saved here because worker.rs deletes the Deno global before user code runs
const core = Deno.core;
const ops = core.ops;

function formatError(error) {
    if (typeof error.stack === 'string' && error.stack !== '') {
        return error.stack;
    }
    // Gives the name and the message
    return String(error);
}

// JSON.stringify turns an Error into {}, because its fields are not enumerable
function replaceError(key, value) {
    if (value instanceof Error) {
        return formatError(value);
    }
    return value;
}

function formatArgument(arg) {
    if (arg instanceof Error) {
        return formatError(arg);
    }
    if (typeof arg === 'object' && arg !== null) {
        try {
            return JSON.stringify(arg, replaceError);
        } catch (e) {
            return String(arg);
        }
    }
    return String(arg);
}

function writeLog(level, args) {
    ops.op_log(level, args.map(formatArgument).join(' '));
}

globalThis.console = {
    log: (...args) => writeLog('log', args),
    info: (...args) => writeLog('info', args),
    warn: (...args) => writeLog('warn', args),
    error: (...args) => writeLog('error', args),
    debug: (...args) => writeLog('debug', args),
};

// Global vortex object for future API extensions
globalThis.vortex = {
    version: '0.1.0',
    platform: 'vortex-runtime',
};

let nextTimerId = 0;

// Maps a timer id to the promise of its current sleep. Clearing a timer removes its id.
const activeTimers = new Map();

function toWholeMilliseconds(delay) {
    const ms = Math.floor(Number(delay));
    // NaN, Infinity and negative delays cannot be slept for
    if (!Number.isFinite(ms) || ms < 0) {
        return 0;
    }
    return ms;
}

function sleep(id, delay) {
    const promise = ops.op_sleep(BigInt(toWholeMilliseconds(delay)));
    activeTimers.set(id, promise);
    return promise;
}

async function runTimeout(id, callback, delay, args) {
    await sleep(id, delay);

    // The timer may have been cleared during the sleep
    if (activeTimers.has(id)) {
        activeTimers.delete(id);
        if (typeof callback === 'function') {
            callback(...args);
        }
    }
}

async function runInterval(id, callback, delay, args) {
    await sleep(id, delay);
    while (activeTimers.has(id)) {
        if (typeof callback === 'function') {
            callback(...args);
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

globalThis.setTimeout = (callback, delay = 0, ...args) => {
    const id = ++nextTimerId;
    runTimeout(id, callback, delay, args);
    return id;
};

globalThis.setInterval = (callback, delay = 0, ...args) => {
    const id = ++nextTimerId;
    runInterval(id, callback, delay, args);
    return id;
};

globalThis.clearTimeout = clearTimer;
globalThis.clearInterval = clearTimer;
