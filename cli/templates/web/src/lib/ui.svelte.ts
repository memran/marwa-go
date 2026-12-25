// Messages, questions and the theme.
export const toasts = $state<{ id: number; text: string; bad: boolean }[]>([]);
let last = 0;

export function toast(text: string, bad = false) {
	const id = ++last;
	toasts.push({ id, text, bad });
	setTimeout(() => dismiss(id), bad ? 9000 : 4000);
}

export function dismiss(id: number) {
	const i = toasts.findIndex((t) => t.id === id);
	if (i >= 0) toasts.splice(i, 1);
}

type Question = { title: string; text: string; action: string; danger: boolean; answer: (yes: boolean) => void };
export const question = $state<{ now: Question | null }>({ now: null });

export function ask(title: string, text: string, action: string, danger = true): Promise<boolean> {
	return new Promise((resolve) => {
		question.now = { title, text, action, danger, answer: (yes) => ((question.now = null), resolve(yes)) };
	});
}

/** Runs an action and tells how it went. */
export async function attempt(done: string, action: () => Promise<unknown>): Promise<boolean> {
	try {
		await action();
		toast(done);
		return true;
	} catch (e) {
		toast((e as Error).message, true);
		return false;
	}
}

export const theme = $state({ dark: false });

export function startTheme() {
	const stored = localStorage.getItem('theme');
	setTheme(stored ? stored === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches, false);
}

export function setTheme(dark: boolean, keep = true) {
	theme.dark = dark;
	document.documentElement.dataset.theme = dark ? 'dark' : 'light';
	if (keep) localStorage.setItem('theme', dark ? 'dark' : 'light');
}
