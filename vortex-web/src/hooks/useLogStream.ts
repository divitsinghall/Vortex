'use client';

import { useEffect, useRef, useCallback } from 'react';
import axios from 'axios';
import { useVortexStore, LogEntry } from '@/store/useVortexStore';

// Next.js replaces this value at build time
const WS_BASE_URL = process.env.NEXT_PUBLIC_WS_URL || 'ws://localhost:8080';

/**
 * Hook for real-time log streaming via WebSocket
 *
 * Connects to /ws/{functionId} on the API when a function is running
 * and appends incoming log messages to the console in real-time.
 *
 * # Race Condition Note (MVP Acceptable)
 *
 * The WebSocket connection might be established AFTER the function has started
 * executing. This means the client may miss the first few log messages.
 * This is acceptable for MVP as it still provides value for longer-running functions.
 *
 * @param functionId - The function ID to stream logs for, or null if not streaming
 */
export function useLogStream(functionId: string | null) {
    const wsRef = useRef<WebSocket | null>(null);
    const { appendLog, status } = useVortexStore();

    useEffect(() => {
        // Only connect when we have a function ID and the function is running
        if (!functionId || status !== 'running') {
            return;
        }

        let stopped = false;
        let ws: WebSocket | null = null;

        const connect = async () => {
            let ticket = '';
            try {
                const response = await axios.post<{ ticket: string }>(`/api/ws-ticket/${functionId}`, {});
                ticket = response.data.ticket;
            } catch {
                console.error('[useLogStream] Could not get a ticket, so this run has no live logs');
                return;
            }
            // The run can end while the ticket is on its way
            if (stopped) {
                return;
            }

            let wsUrl = `${WS_BASE_URL}/ws/${functionId}`;
            // Not logged below, because the ticket is a secret
            if (ticket) {
                wsUrl += `?ticket=${ticket}`;
            }

            console.log(`[useLogStream] Connecting to log stream for ${functionId}`);
            ws = new WebSocket(wsUrl);
            wsRef.current = ws;

            ws.onopen = () => {
                console.log(`[useLogStream] Connected to log stream for ${functionId}`);
            };

            ws.onmessage = (event) => {
                try {
                    // Parse the log entry JSON from the Rust runtime
                    const logEntry: LogEntry = JSON.parse(event.data);
                    // Append to the console output in real-time
                    appendLog(logEntry);
                } catch (e) {
                    console.error('[useLogStream] Failed to parse log message:', e);
                }
            };

            // The event is not logged, because it holds the address with the ticket
            ws.onerror = () => {
                console.error('[useLogStream] WebSocket error');
            };

            ws.onclose = (event) => {
                console.log(`[useLogStream] Disconnected from log stream (code: ${event.code})`);
            };
        };
        connect();

        // Cleanup on unmount or when dependencies change
        return () => {
            stopped = true;
            if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
                console.log('[useLogStream] Closing WebSocket connection');
                ws.close();
            }
            wsRef.current = null;
        };
    }, [functionId, status, appendLog]);

    /**
     * Manually disconnect the WebSocket
     */
    const disconnect = useCallback(() => {
        if (wsRef.current) {
            wsRef.current.close();
            wsRef.current = null;
        }
    }, []);

    return { disconnect };
}
