#!/usr/bin/env node
// Builds go-eta-guide.html. Usage: node docs/onboarding/build.mjs [--strict] [--notes dir] [--chapters dir] [--out file]
import { spawnSync } from 'node:child_process';
import { readFileSync, writeFileSync, existsSync, readdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join, resolve } from 'node:path';
import { listFiles, readSource, notesName, splitLines, validate } from './check.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const argv = process.argv.slice(2);
const opt = (name, dflt) => { const i = argv.indexOf(name); return i < 0 ? dflt : resolve(argv[i + 1]); };
const strict = argv.includes('--strict');
const notesDir = opt('--notes', join(HERE, 'notes')), chapDir = opt('--chapters', join(HERE, 'chapters'));
const out = opt('--out', join(HERE, 'go-eta-guide.html'));
const shell = (f) => readFileSync(join(HERE, 'shell', f));
const problems = [], notices = [];

/* ---------- reading order: [station, side stops...] ---------- */
const T = 'cmd/eta-init/';
const ORDER = [
  ['go.mod', 'go.sum', 'deps_test.go', '.gitignore', 'LICENSE'],
  ['amount.go', 'amount_test.go'], ['errors.go'], ['serialize.go', 'serialize_test.go'],
  ['client.go', 'client_test.go', 'client_options_test.go', 'client_truncated_test.go'],
  ['internal/taxcalc/taxcalc.go', 'internal/taxcalc/taxcalc_test.go'],
  ['queue/queue.go'], ['queue/runner.go', 'queue/runner_test.go', 'queue/claim_test.go', 'queue/hold_test.go', 'queue/example_test.go', 'queue/example_store_test.go'],
  ['signer/signer.go'], ['signer/token.go', 'signer/token_test.go'], ['signer/pkcs12.go', 'signer/pkcs12_test.go'],
  ['signer/select.go', 'signer/select_test.go'], ['signer/winstore_windows.go'], ['signer/winstore_other.go'],
  ['cades/cades.go', 'cades/cades_test.go'],
  ['invoice/document.go'], ['invoice/build.go', 'invoice/build_test.go'], ['invoice/sign.go', 'invoice/sign_test.go'],
  ['invoice/api.go', 'invoice/api_test.go'], ['invoice/transport.go', 'invoice/export_test.go', 'invoice/phase_test.go', 'invoice/example_test.go'],
  ['receipt/document.go'], ['receipt/build.go', 'receipt/build_test.go', 'receipt/insured_test.go'], ['receipt/uuid.go'],
  ['receipt/api.go'], ['receipt/transport.go', 'receipt/example_test.go'],
  ['codes/codes.go', 'codes/codes_test.go'], ['codes/api.go', 'codes/reuse_test.go'], ['codes/lists/lists.go', 'codes/lists/lists_test.go'],
  ['doctypes/doctypes.go', 'doctypes/doctypes_test.go'], ['taxrules/taxrules.go', 'taxrules/taxrules_test.go', 'taxrules/zone_test.go'],
  ['messages/messages.go', 'messages/messages_test.go'], ['messages/signature.go'],
  ['etatest/fake.go', 'etatest/e2e_test.go'], ['etatest/receipts.go'], ['etatest/cert.go'],
  [T + 'main.go', T + 'main_test.go', T + 'create_linux_test.go', T + 'testdata/pin_store.go.txt', T + 'testdata/pin_test.go.txt'],
  [T + 'templates/port.go.tmpl'], [T + 'templates/eta_on.go.tmpl'], [T + 'templates/eta_off.go.tmpl'], [T + 'templates/store_on.go.tmpl'],
  ['README.md', 'readme_test.go'], ['.github/workflows/ci.yml'],
];
const lineOf = (p) => /^(amount|serialize|errors|client)|^testdata\//.test(p) ? 'core'
  : /^(signer|cades|invoice)\//.test(p) ? 'invoice' : /^(receipt|internal\/taxcalc)\//.test(p) ? 'receipt'
  : p.startsWith('queue/') ? 'queue' : /^(codes|doctypes|taxrules|messages)\//.test(p) ? 'ref' : 'tools';

const listed = listFiles();
const files = [];
const seen = new Set();
const push = (path, parent) => { if (listed.includes(path) && !seen.has(path)) { seen.add(path); files.push({ path, parent, line: lineOf(path) }); } };
for (const [main, ...side] of ORDER) { push(main, null); for (const s of side) push(s, main); }
for (const p of listed) { // data comes last
  if (seen.has(p)) continue;
  if (p.startsWith('codes/lists/data/')) push(p, 'codes/lists/lists.go');
  else if (p.startsWith('testdata/')) push(p, 'serialize.go');
  else { problems.push(`${p}: not in the reading order of build.mjs`); push(p, 'go.mod'); }
}

/* ---------- sources and notes ---------- */
let noted = 0;
for (const f of files) {
  f.src = readSource(f.path);
  const file = join(notesDir, notesName(f.path));
  f.notes = null;
  if (!existsSync(file)) continue;
  const raw = readFileSync(file, 'utf8');
  const { errors } = validate(f.path, raw, splitLines(f.src).length);
  if (errors.length) notices.push(`${f.path}: ${errors.length} notes problem(s), first: ${errors[0]}`);
  try {
    const n = JSON.parse(raw);
    // keep only what the page can safely render
    n.segments = (Array.isArray(n.segments) ? n.segments : []).filter((s) => s && Number.isInteger(s.from) && Number.isInteger(s.to));
    n.quiz = (Array.isArray(n.quiz) ? n.quiz : []).filter((q) => q && Array.isArray(q.options));
    n.before = Array.isArray(n.before) ? n.before : [];
    n.title ||= f.path; n.summary ||= '';
    f.notes = n; noted++;
  } catch { /* reported by validate */ }
}

/* ---------- glossary and chapters ---------- */
const glossary = JSON.parse(shell('glossary.json'));
const terms = new Set(glossary.map((t) => t.id));
if (terms.size !== glossary.length) problems.push('glossary.json: duplicate ids');
const chapters = [], fragments = [];
const names = existsSync(chapDir) ? readdirSync(chapDir).filter((f) => f.endsWith('.html')).sort() : [];
if (!names.length) problems.push('no chapters found');
names.forEach((name, i) => {
  const html = readFileSync(join(chapDir, name), 'utf8');
  const m = /^\s*<!--\s*(\{[\s\S]*?\})\s*-->/.exec(html);
  let meta;
  try { meta = JSON.parse(m[1]); } catch { problems.push(`chapters/${name}: missing or invalid metadata comment`); return; }
  if (!meta.id || !meta.title) return problems.push(`chapters/${name}: metadata needs id and title`);
  if (chapters.some((c) => c.id === meta.id)) return problems.push(`chapters/${name}: duplicate id ${meta.id}`);
  if (!html.includes(`id="ch-${meta.id}"`)) problems.push(`chapters/${name}: no element with id="ch-${meta.id}"`);
  if (!/^\d+-/.test(name) || parseInt(name, 10) !== i + 1) problems.push(`chapters/${name}: expected number ${i + 1} (a chapter is missing?)`);
  if (/(src|href)\s*=\s*["']https?:|url\(\s*["']?https?:|@import/i.test(html)) problems.push(`chapters/${name}: refers to the network`);
  chapters.push(meta); fragments.push(html.slice(m[0].length));
});
const chapterText = fragments.join('\n');
for (const m of chapterText.matchAll(/data-term=["']([\w-]+)["']/g)) if (!terms.has(m[1])) problems.push(`glossary: no entry "${m[1]}" (used in a chapter)`);
for (const m of chapterText.matchAll(/#\/learn\/([\w-]+)/g)) if (!chapters.some((c) => c.id === m[1])) problems.push(`chapters link to unknown chapter "${m[1]}"`);
for (const m of chapterText.matchAll(/#\/read\/([\w./-]+)/g)) if (!seen.has(m[1])) problems.push(`chapters link to unknown file "${m[1]}"`);

/* ---------- assemble ---------- */
const b64 = (f) => shell('fonts/' + f).toString('base64');
const face = (family, file, style, range) => `@font-face{font-family:"${family}";font-style:${style};font-weight:${range};font-display:swap;src:url(data:font/woff2;base64,${b64(file)}) format("woff2")}`;
// The font licence asks that every copy carries its text and copyright notices.
const licences = ['OFL-Overpass.txt', 'OFL-JetBrainsMono.txt'].map((f) => shell('fonts/' + f).toString().replaceAll('\r\n', '\n').trim()).join('\n\n');
const fonts = `/* Embedded fonts: Overpass and JetBrains Mono, latin subsets.

${licences}
*/
${face('Overpass', 'overpass.woff2', 'normal', '100 900')}
${face('Overpass', 'overpass-italic.woff2', 'italic', '100 900')}
${face('JetBrains Mono', 'mono.woff2', 'normal', '100 800')}`;
const data = JSON.stringify({ files, chapters, glossary }).replaceAll('<', '\\u003c');
const app = shell('app.js').toString().replace(/<\/(script)/gi, '<\\/$1');
// chapters are written into the hidden store so their scripts run with their section in the document
const parts = { '/*FONTS*/': fonts, '/*STYLE*/': shell('style.css') + '\n' + shell('app.css'), '/*DATA*/': data, '/*APP*/': app };
let page = shell('template.html').toString()
  .replace('<div id="chapterStore" hidden></div>', () => `<div id="chapterStore" hidden>\n<script>window.GuideChapters=window.GuideChapters||{};</script>\n${chapterText}\n</div>`);
for (const [k, v] of Object.entries(parts)) page = page.replace(k, () => v);
writeFileSync(out, page);

console.log(`${out}\n${(page.length / 1024 / 1024).toFixed(2)} MB, ${files.length} files, ${noted} with notes, ${chapters.length} chapters, ${glossary.length} terms`);
for (const n of notices) console.warn('notes: ' + n);
for (const p of problems) console.warn('problem: ' + p);
if (strict) {
  const check = spawnSync(process.execPath, [join(HERE, 'check.mjs')], { stdio: 'inherit' });
  if (check.status !== 0 || problems.length) { console.error('strict build FAILED'); process.exit(1); }
  console.log('strict build OK');
}
