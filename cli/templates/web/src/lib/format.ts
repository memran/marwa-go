const integers = new Intl.NumberFormat('en');
export const count = (v: unknown) => (v === null || v === undefined ? '–' : integers.format(Number(v)));

/** Prices are in the smallest unit of the currency, such as cents. */
export function price(units: number, currency: string): string {
	try {
		const f = new Intl.NumberFormat('en', { style: 'currency', currency, trailingZeroDisplay: 'stripIfInteger' });
		return f.format(units / 10 ** (f.resolvedOptions().maximumFractionDigits ?? 2));
	} catch {
		return units / 100 + ' ' + currency; // a currency of your own
	}
}

const moments = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const days = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
export const time = (v: string | null | undefined) => (v ? moments.format(new Date(v)) : '–');
export const day = (v: string | null | undefined) => (v ? days.format(new Date(v)) : '–');

export const words = (v: unknown) => {
	const s = String(v ?? '').replace(/[_.-]+/g, ' ').toLowerCase();
	return s.charAt(0).toUpperCase() + s.slice(1);
};

export type Tone = 'good' | 'warning' | 'critical' | 'neutral' | 'accent';
const tones: Record<string, Tone> = { active: 'good', on: 'good', delivered: 'good', trial: 'accent', waiting: 'warning', past_due: 'warning', suspended: 'critical', disabled: 'critical', canceled: 'neutral' };
export const tone = (v: unknown): Tone => tones[String(v).toLowerCase()] ?? 'neutral';

/** The most telling parts of what a browser says about itself. */
export function browser(agent: string): string {
	const name = [['Edg/', 'Edge'], ['OPR/', 'Opera'], ['Firefox/', 'Firefox'], ['Chrome/', 'Chrome'], ['Safari/', 'Safari']].find(([s]) => agent.includes(s))?.[1];
	const system = [['Android', 'Android'], ['iPhone', 'iPhone'], ['iPad', 'iPad'], ['Windows', 'Windows'], ['Mac OS', 'Mac'], ['Linux', 'Linux']].find(([s]) => agent.includes(s))?.[1];
	return name ? name + (system ? ' on ' + system : '') : agent.slice(0, 40) || 'Unknown';
}
