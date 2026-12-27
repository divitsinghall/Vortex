'use client';

import { create } from 'zustand';

export interface LogEntry {
    timestamp: string;
    level: string;
    message: string;
}

export type ExecutionStatus = 'idle' | 'deploying' | 'running' | 'success' | 'error';

interface VortexState {
    code: string;
    setCode: (code: string) => void;

    logs: LogEntry[];
    output: unknown;
    executionTime: number | null;
    error: string | null;
    status: ExecutionStatus;

    functionId: string | null;
    setFunctionId: (id: string | null) => void;

    startExecution: () => void;
    setDeploying: () => void;
    setRunning: () => void;
    setSuccess: (result: { logs: LogEntry[]; output: unknown; executionTime: number }) => void;
    setError: (error: string, logs?: LogEntry[]) => void;
    reset: () => void;

    appendLog: (log: LogEntry) => void;
}

const DEFAULT_CODE = `// Welcome to Vortex! 🌀
// Write your JavaScript function below.
// Use console.log() for logging and 'return' to output a value.

console.log("Hello, Vortex!");

const result = {
  message: "Hello from Vortex!",
  timestamp: new Date().toISOString(),
  computation: 21 * 2
};

console.log("Computed result:", result);

return result;
`;

export const useVortexStore = create<VortexState>((set) => ({
    code: DEFAULT_CODE,
    logs: [],
    output: null,
    executionTime: null,
    error: null,
    status: 'idle',
    functionId: null,

    setCode: (code) => set({ code }),

    startExecution: () => set({
        status: 'deploying',
        logs: [],
        output: null,
        executionTime: null,
        error: null,
        functionId: null,
    }),

    setDeploying: () => set({ status: 'deploying' }),

    setRunning: () => set({ status: 'running' }),

    setSuccess: ({ logs, output, executionTime }) => set({
        status: 'success',
        logs,
        output,
        executionTime,
        error: null,
    }),

    setError: (error, logs) => {
        set({ status: 'error', error });
        // A timeout or network error has no logs, so the streamed ones are kept
        if (logs !== undefined) {
            set({ logs });
        }
    },

    reset: () => set({
        logs: [],
        output: null,
        executionTime: null,
        error: null,
        status: 'idle',
        functionId: null,
    }),

    setFunctionId: (id) => set({ functionId: id }),

    appendLog: (log) => set((state) => {
        // After the run, the response already has every line
        if (state.status !== 'running') {
            return state;
        }
        return { logs: [...state.logs, log] };
    }),
}));
