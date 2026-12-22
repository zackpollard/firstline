import { writeFileSync } from 'node:fs';
import { words, toolActions } from './src/lib/words.ts';

const labels = {
	toolAsk: Object.fromEntries(Object.entries(toolActions).map(([name, [ask]]) => [name, ask])),
	toolDoing: Object.fromEntries(Object.entries(toolActions).map(([name, [, doing]]) => [name, doing]))
};
for (const key of ['severity', 'incidentStatus', 'componentStatus', 'runStatus', 'callStatus', 'callEnding', 'toolClass']) {
	labels[key] = Object.fromEntries(
		Object.entries(words[key]).map(([name, word]) => [name, key === 'toolClass' ? word.means : word.label])
	);
}
writeFileSync(new URL('../internal/words/words.json', import.meta.url), JSON.stringify(labels, null, 2) + '\n');
