import { checkHealth, forwardPost, notFound } from '@/lib/apiProxy';

export async function GET(request: Request) {
    return checkHealth(request);
}

export async function POST(request: Request) {
    return forwardPost(request);
}

// Next.js answers 405 or 204 for methods that are not listed here
export {
    notFound as HEAD,
    notFound as PUT,
    notFound as PATCH,
    notFound as DELETE,
    notFound as OPTIONS,
};
