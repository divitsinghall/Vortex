// Run with: npm test
import test from 'node:test';
import assert from 'node:assert/strict';
import { formatTime } from './formatTime.ts';

test('only the local time with milliseconds is shown', () => {
    process.env.TZ = 'UTC';
    assert.equal(formatTime('2026-12-27T22:04:43.643373888+00:00'), '22:04:43.643');
    assert.equal(formatTime('2026-12-27T00:04:03.007+00:00'), '00:04:03.007');

    process.env.TZ = 'America/Chicago';
    assert.equal(formatTime('2026-12-27T22:04:43.643373888+00:00'), '16:04:43.643');
});

test('a timestamp that is not a date is shown as it is', () => {
    assert.equal(formatTime(''), '');
    assert.equal(formatTime('unknown'), 'unknown');
});
