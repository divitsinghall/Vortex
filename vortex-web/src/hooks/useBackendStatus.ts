'use client';

import { useEffect, useState } from 'react';

const CHECK_INTERVAL_MS = 10000;

export type BackendStatus = 'checking' | 'connected' | 'disconnected';

/** Asks the dashboard server every 10 seconds if the API answers. */
export function useBackendStatus(): BackendStatus {
    const [status, setStatus] = useState<BackendStatus>('checking');

    useEffect(() => {
        const check = async () => {
            try {
                const response = await fetch('/api/health', { cache: 'no-store' });
                if (response.ok) {
                    setStatus('connected');
                } else {
                    setStatus('disconnected');
                }
            } catch {
                // The dashboard server itself cannot be reached
                setStatus('disconnected');
            }
        };

        check();
        const timer = setInterval(check, CHECK_INTERVAL_MS);
        return () => clearInterval(timer);
    }, []);

    return status;
}
