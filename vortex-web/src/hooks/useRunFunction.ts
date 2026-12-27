'use client';

import { useCallback } from 'react';
import axios, { AxiosError } from 'axios';
import { useVortexStore, LogEntry } from '@/store/useVortexStore';
import { useLogStream } from './useLogStream';

// These types must match the responses of the Go API
interface DeployResponse {
    function_id: string;
}

interface ExecuteResponse {
    output: unknown;
    logs: LogEntry[];
    execution_time_ms: number;
}

interface ApiError {
    error: string;
    message: string;
    logs?: LogEntry[]; // only when the function itself failed
}

/** Deploys the code in the editor as a new function and runs it. */
export function useRunFunction() {
    const {
        code,
        status,
        functionId,
        startExecution,
        setRunning,
        setFunctionId,
        setSuccess,
        setError,
    } = useVortexStore();

    // Connects as soon as the status is 'running'
    useLogStream(functionId);

    const isRunning = status === 'deploying' || status === 'running';

    const run = useCallback(async () => {
        if (isRunning) return;

        startExecution();

        try {
            const deployResponse = await axios.post<DeployResponse>('/api/deploy', {
                code,
            });

            const { function_id } = deployResponse.data;

            setFunctionId(function_id);

            setRunning();

            const executeResponse = await axios.post<ExecuteResponse>(
                `/api/execute/${function_id}`,
                {}, // the server route accepts only JSON requests
            );

            const { output, logs, execution_time_ms } = executeResponse.data;

            // The stream can miss lines that were logged before it connected
            setSuccess({
                logs,
                output,
                executionTime: execution_time_ms,
            });
        } catch (err) {
            const axiosError = err as AxiosError<ApiError>;

            let errorMessage = 'An unexpected error occurred';

            if (axiosError.response?.data?.message) {
                errorMessage = axiosError.response.data.message;
            } else if (axiosError.response?.status === 503) {
                errorMessage = 'Server at capacity. Please try again later.';
            } else if (axiosError.response?.status === 504) {
                errorMessage = 'Function execution timed out.';
            } else if (axiosError.code === 'ERR_NETWORK') {
                errorMessage = 'Cannot connect to the Vortex API. Is the backend running?';
            } else if (axiosError.message) {
                errorMessage = axiosError.message;
            }

            setError(errorMessage, axiosError.response?.data?.logs);
        }
    }, [code, isRunning, startExecution, setRunning, setFunctionId, setSuccess, setError]);

    return {
        run,
        isRunning,
    };
}

