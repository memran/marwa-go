export type Row = Record<string, any>;

export class ApiError extends Error {
	constructor(
		public status: number,
		public code: string,
		message: string,
		public fields: Record<string, string> = {}
	) {
		super(message);
	}
}

let onSignedOut = () => {};
export function whenSignedOut(f: () => void) {
	onSignedOut = f;
}

// Messages of the server start in lower case. Email addresses stay as they are.
const sentence = (s: string) => (/^\S+@/.test(s) ? s : s.charAt(0).toUpperCase() + s.slice(1)) + (/[.!?]$/.test(s) ? '' : '.');

export function url(path: string, query: Row = {}) {
	const q = new URLSearchParams();
	for (const [k, v] of Object.entries(query)) if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
	const s = q.toString();
	return '/api/v1' + path + (s ? '?' + s : '');
}

async function call(method: string, address: string, body?: unknown): Promise<any> {
	let response: Response;
	try {
		response = await fetch(address, {
			method,
			headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
			body: body === undefined ? undefined : JSON.stringify(body)
		});
	} catch {
		throw new ApiError(0, 'unreachable', 'The server cannot be reached. Check the connection and try again.');
	}
	if (response.status === 204) return null;
	const answer = await response.json().catch(() => null);
	if (response.ok) return answer;
	const code: string = answer?.error?.code ?? '';
	if (code === 'unauthorized' && !address.endsWith('/auth/login')) onSignedOut();
	throw new ApiError(response.status, code, sentence(answer?.error?.message ?? 'The request failed (' + response.status + ')'), answer?.error?.fields);
}

export const get = (path: string, query?: Row) => call('GET', url(path, query));
export const post = (path: string, body: unknown = {}) => call('POST', url(path), body);
export const put = (path: string, body: unknown) => call('PUT', url(path), body);
export const del = (path: string) => call('DELETE', url(path));
