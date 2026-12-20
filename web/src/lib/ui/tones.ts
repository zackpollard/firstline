import type { Tone } from '#lib/words.ts';

/** Text in a tone, readable on every background. */
export const toneText: Record<Tone, string> = {
	ok: 'text-ok-text',
	warn: 'text-warn-text',
	bad: 'text-bad-text',
	work: 'text-work-text',
	idle: 'text-idle-text',
	call: 'text-call-text'
};

/** The stronger colour for glyphs and bars. Too light for text in some themes. */
export const toneMark: Record<Tone, string> = {
	ok: 'text-ok',
	warn: 'text-warn',
	bad: 'text-bad',
	work: 'text-work',
	idle: 'text-idle',
	call: 'text-call'
};

export const toneSoft: Record<Tone, string> = {
	ok: 'bg-ok-soft text-ok-text',
	warn: 'bg-warn-soft text-warn-text',
	bad: 'bg-bad-soft text-bad-text',
	work: 'bg-work-soft text-work-text',
	idle: 'bg-idle-soft text-idle-text',
	call: 'bg-call-soft text-call-text'
};
