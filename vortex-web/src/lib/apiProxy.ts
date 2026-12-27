// Forwards the dashboard's calls to the Vortex API and adds the API token.
// This file runs on the server only, so the browser never receives the token.

const MAX_BODY_BYTES = 1024 * 1024;

// Shorter than the 10 seconds between two checks, so checks do not pile up
const HEALTH_TIMEOUT_MS = 5000;

const UUID = '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}';
const FUNCTION_PATH = new RegExp(`^/api/(execute|ws-ticket)/(${UUID})$`);

function apiAddress(): string {
    return process.env.VORTEX_API_URL || 'http://localhost:8080';
}

function errorResponse(status: number, error: string, message: string): Response {
    return Response.json({ error, message }, { status });
}

export async function notFound(): Promise<Response> {
    return errorResponse(404, 'Not Found', 'Unknown API route');
}

/** Returns the API path for a dashboard path, or null if the dashboard does not use it. */
function apiPath(path: string): string | null {
    if (path === '/api/deploy') {
        return '/deploy';
    }

    const match = FUNCTION_PATH.exec(path);
    if (match === null) {
        return null;
    }
    // Only a checked UUID gets here, so the request cannot choose another address
    const functionId = match[2];
    if (match[1] === 'execute') {
        return `/execute/${functionId}`;
    }
    return `/ws-ticket/${functionId}`;
}

/** Reports whether the request comes from a page of this dashboard. */
function isFromDashboard(request: Request): boolean {
    const allowed = process.env.VORTEX_ALLOWED_ORIGINS || 'http://localhost:3000,http://127.0.0.1:3000';
    const origins = allowed.split(',').map((item) => item.trim());

    // Compared with a fixed list and not the Host header, which another site can control
    const origin = request.headers.get('origin');
    return origin !== null && origins.includes(origin);
}

function isJson(request: Request): boolean {
    const contentType = request.headers.get('content-type') || '';
    return contentType.split(';')[0].trim().toLowerCase() === 'application/json';
}

/** Reads the body, or returns null as soon as it is over the limit. */
async function readBody(request: Request): Promise<Buffer | null> {
    const chunks: Uint8Array[] = [];
    if (request.body === null) {
        return Buffer.concat(chunks);
    }

    let size = 0;
    const reader = request.body.getReader();
    while (true) {
        const { done, value } = await reader.read();
        if (done) {
            return Buffer.concat(chunks);
        }
        size += value.byteLength;
        if (size > MAX_BODY_BYTES) {
            await reader.cancel();
            return null;
        }
        chunks.push(value);
    }
}

/** Answers 200 if the API is healthy and 502 if not. The API needs no token for this. */
export async function checkHealth(request: Request): Promise<Response> {
    if (new URL(request.url).pathname !== '/api/health') {
        return notFound();
    }

    try {
        const response = await fetch(`${apiAddress()}/health`, {
            cache: 'no-store',
            redirect: 'manual',
            signal: AbortSignal.timeout(HEALTH_TIMEOUT_MS),
        });
        if (response.ok) {
            return Response.json({ status: 'healthy' });
        }
    } catch {
        // Not reachable, so the answer is the same as for an unhealthy API
    }
    return errorResponse(502, 'Bad Gateway', 'The Vortex API is not healthy');
}

export async function forwardPost(request: Request): Promise<Response> {
    const path = apiPath(new URL(request.url).pathname);
    if (path === null) {
        return notFound();
    }
    if (!isFromDashboard(request)) {
        return errorResponse(403, 'Forbidden', 'Requests must come from the dashboard');
    }
    if (!isJson(request)) {
        return errorResponse(403, 'Forbidden', 'The content type must be application/json');
    }

    const body = await readBody(request);
    if (body === null) {
        return errorResponse(413, 'Request Entity Too Large', 'Request body is larger than 1 MB');
    }

    const token = process.env.VORTEX_API_TOKEN;
    try {
        const headers = new Headers({ 'Content-Type': 'application/json' });
        if (token) {
            headers.set('Authorization', `Bearer ${token}`);
        }
        const response = await fetch(apiAddress() + path, {
            method: 'POST',
            headers,
            body: new Uint8Array(body),
            cache: 'no-store',
            redirect: 'manual',
            signal: request.signal,
        });
        return new Response(response.body, {
            status: response.status,
            headers: { 'Content-Type': response.headers.get('content-type') || 'application/json' },
        });
    } catch {
        // The error is not logged, because it can contain the token if the token is malformed
        return errorResponse(502, 'Bad Gateway', 'Cannot connect to the Vortex API. Is the backend running?');
    }
}
