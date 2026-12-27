// Run with: npm test
import test from 'node:test';
import assert from 'node:assert/strict';
import { useVortexStore } from './useVortexStore.ts';

const line = (message) => ({ timestamp: '', level: 'log', message });

function startRunWithOneStreamedLine() {
    useVortexStore.getState().startExecution();
    useVortexStore.getState().setRunning();
    useVortexStore.getState().appendLog(line('b'));
}

test('the full logs replace the streamed logs after a run', () => {
    startRunWithOneStreamedLine();
    const logs = [line('a'), line('b')];
    useVortexStore.getState().setSuccess({ logs, output: 1, executionTime: 1 });
    assert.deepEqual(useVortexStore.getState().logs, logs);
});

test('the full logs replace the streamed logs after a script error', () => {
    startRunWithOneStreamedLine();
    const logs = [line('a'), line('b')];
    useVortexStore.getState().setError('Error: boom', logs);
    assert.deepEqual(useVortexStore.getState().logs, logs);
});

test('the streamed logs are kept when an error has no logs', () => {
    startRunWithOneStreamedLine();
    useVortexStore.getState().setError('timed out');
    assert.deepEqual(useVortexStore.getState().logs, [line('b')]);
});

test('a streamed line that arrives after the run is ignored', () => {
    startRunWithOneStreamedLine();
    useVortexStore.getState().setSuccess({ logs: [line('b')], output: 1, executionTime: 1 });
    useVortexStore.getState().appendLog(line('b'));
    assert.deepEqual(useVortexStore.getState().logs, [line('b')]);
});
