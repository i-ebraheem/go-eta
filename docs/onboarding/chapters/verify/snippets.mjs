// Checks that every quoted snippet equals its source lines, and that every
// #/read link points inside its file. With --lines it also prints each target line.
import { readFileSync, readdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const chapters = join(dirname(fileURLToPath(import.meta.url)), '..');
const repo = join(chapters, '../../..');
const cache = new Map();
const lines = f => cache.get(f) ?? cache.set(f, readFileSync(join(repo, f), 'utf8').split(/\r?\n/)).get(f);
const unescape = s => s.replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#x27;|&#39;/g, "'").replace(/&amp;/g, '&');

let snippets = 0, links = 0, bad = 0;
const fail = m => { bad++; console.log('BAD ' + m); };
for (const name of readdirSync(chapters).filter(n => n.endsWith('.html')).sort()) {
  const text = readFileSync(join(chapters, name), 'utf8');
  for (const m of text.matchAll(/<pre class="code" data-src="([^"]+)" data-from="(\d+)" data-to="(\d+)"[^>]*><code>([\s\S]*?)<\/code><\/pre>/g)) {
    const [, file, from, to, body] = m;
    snippets++;
    if (unescape(body) !== lines(file).slice(from - 1, +to).join('\n')) fail(`${name}: snippet ${file} ${from}-${to}`);
  }
  for (const m of text.matchAll(/#\/read\/([\w./-]+)(?:\?L=(\d+))?/g)) {
    const [, file, n] = m;
    links++;
    let target;
    try { target = lines(file)[(+n || 1) - 1]; } catch { }
    if (target === undefined) fail(`${name}: link ${file}:${n}`);
    else if (process.argv.includes('--lines')) console.log(`${name.slice(0, 2)} ${file}:${n ?? '-'} | ${target.trim().slice(0, 90)}`);
  }
}
console.log(`${snippets} snippets, ${links} links, ${bad} problems`);
process.exit(bad ? 1 : 0);
