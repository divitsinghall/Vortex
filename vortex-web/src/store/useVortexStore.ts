'use client';

import { create } from 'zustand';

/**
 * Log entry from the vortex-runtime
 */
export interface LogEntry {
    timestamp: string;
    level: string;
    message: string;
}

/**
 * Execution status
 */
export type ExecutionStatus = 'idle' | 'deploying' | 'running' | 'success' | 'error';

/**
 * Vortex IDE state
 */
interface VortexState {
    // Editor content
    code: string;
    setCode: (code: string) => void;

    // Execution results
    logs: LogEntry[];
    output: unknown;
    executionTime: number | null;
    error: string | null;
    status: ExecutionStatus;

    // Real-time streaming state
    functionId: string | null;
    setFunctionId: (id: string | null) => void;

    // Actions
    startExecution: () => void;
    setDeploying: () => void;
    setRunning: () => void;
    setSuccess: (result: { logs: LogEntry[]; output: unknown; executionTime: number }) => void;
    setError: (error: string, logs?: LogEntry[]) => void;
    reset: () => void;

    // Real-time log streaming
    appendLog: (log: LogEntry) => void;
}

const DEFAULT_CODE = `// Welcome to Vortex! 🌀
// Write your JavaScript function below.
// Use console.log() for logging and 'return' to output a value.

console.log("Hello, Vortex!");

const result = {
  message: "Hello from the edge!",
  timestamp: new Date().toISOString(),
  computation: 21 * 2
};

console.log("Computed result:", result);

return result;
`;

/**
 * Zustand store for Vortex IDE state management
 */
export const useVortexStore = create<VortexState>((set) => ({
    // Initial state
    code: DEFAULT_CODE,
    logs: [],
    output: null,
    executionTime: null,
    error: null,
    status: 'idle',
    functionId: null,

    // Actions
    setCode: (code) => set({ code }),

    startExecution: () => set({
        status: 'deploying',
        logs: [],
        output: null,
        executionTime: null,
        error: null,
        functionId: null, // Reset function ID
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

    // Real-time streaming actions
    setFunctionId: (id) => set({ functionId: id }),

    appendLog: (log) => set((state) => {
        // After the run, the response already has every line
        if (state.status !== 'running') {
            return state;
        }
        return { logs: [...state.logs, log] };
    }),
}));
