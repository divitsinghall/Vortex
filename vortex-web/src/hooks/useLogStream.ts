'use client';

import { useEffect, useRef, useCallback } from 'react';
import axios from 'axios';
import { useVortexStore, LogEntry } from '@/store/useVortexStore';

// Next.js replaces this value at build time
const WS_BASE_URL = process.env.NEXT_PUBLIC_WS_URL || 'ws://localhost:8080';

/**
 * Adds the live logs of a running function to the console.
 *
 * Lines logged before the WebSocket is connected are missed. useRunFunction replaces the
 * live lines with the full logs when the call ends.
 */
export function useLogStream(functionId: string | null) {
    const wsRef = useRef<WebSocket | null>(null);
    const { appendLog, status } = useVortexStore();

    useEffect(() => {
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
                    const logEntry: LogEntry = JSON.parse(event.data);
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

        return () => {
            stopped = true;
            if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
                console.log('[useLogStream] Closing WebSocket connection');
                ws.close();
            }
            wsRef.current = null;
        };
    }, [functionId, status, appendLog]);

    const disconnect = useCallback(() => {
        if (wsRef.current) {
            wsRef.current.close();
            wsRef.current = null;
        }
    }, []);

    return { disconnect };
}
