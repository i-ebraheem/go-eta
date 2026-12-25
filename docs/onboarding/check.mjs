#!/usr/bin/env node
// Validates notes/*.json (format in README.md). Usage: node docs/onboarding/check.mjs [repo paths...]
import { execFileSync } from 'node:child_process';
import { readFileSync, existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join, resolve } from 'node:path';

const HERE = dirname(fileURLToPath(import.meta.url));
const ROOT = resolve(HERE, '../..');
const git = (...a) => execFileSync('git', ['-C', ROOT, ...a], { encoding: 'utf8', maxBuffer: 1 << 28 });

// The guide covers the working tree: tracked files and new files git does not
// ignore. It leaves out itself and the CLAUDE.md files, which are contracts for
// coding agents.
const covered = (p) => !p.startsWith('docs/onboarding/') && p.split('/').pop() !== 'CLAUDE.md' && existsSync(join(ROOT, p));
export const listFiles = () => [...new Set(git('ls-files', '-z', '-co', '--exclude-standard').split('\0'))].filter((p) => p && covered(p)).sort();
export const readSource = (p) => readFileSync(join(ROOT, p), 'utf8').replaceAll('\r\n', '\n');
/** Real lines: a final newline ends the last line; an empty file still has 1 line. */
export const splitLines = (text) => {
  const l = text.split('\n');
  if (l.length > 1 && l[l.length - 1] === '') l.pop();
  return l;
};
export const notesName = (p) => p.replaceAll('/', '__') + '.json';

export function limits(path) {
  if (/(^|\/)go\.sum$|(^|\/)SOURCE$/.test(path)) return { max: Infinity, soft: Infinity };
  if (path.endsWith('.json')) return { max: Infinity, soft: Infinity };
  if ((path.endsWith('.go') && !path.endsWith('_test.go')) || path.endsWith('.tmpl')) return { max: 20, soft: 14 };
  return { max: 40, soft: 40 };
}

export function validate(path, raw, lineCount) {
  const errors = [], warnings = [];
  const err = (m) => errors.push(m);
  let n;
  try { n = JSON.parse(raw); } catch (e) { return { errors: [`invalid JSON: ${e.message}`], warnings }; }
  if (!n || typeof n !== 'object' || Array.isArray(n)) return { errors: ['top level must be an object'], warnings };
  const str = (v) => typeof v === 'string' && v.trim() !== '';
  const obj = (v) => v && typeof v === 'object' && !Array.isArray(v);
  const known = (o, keys, where) => { for (const k of Object.keys(o)) if (!keys.includes(k)) err(`${where}: unknown key "${k}"`); };
  (function dash(v, where) {
    if (typeof v === 'string') { if (v.includes('\u2014')) err(`${where}: contains an em dash`); }
    else if (v && typeof v === 'object') for (const [k, x] of Object.entries(v)) dash(x, where ? `${where}.${k}` : k);
  })(n, '');
  known(n, ['path', 'title', 'summary', 'before', 'segments', 'quiz', 'try'], 'top level');
  if (n.path !== path) err(`"path" is ${JSON.stringify(n.path)}, expected ${JSON.stringify(path)}`);
  for (const k of ['title', 'summary']) if (!str(n[k])) err(`"${k}" must be a non-empty string`);
  if (!Array.isArray(n.before) || n.before.length > 4 || !n.before.every(str)) err('"before" must be an array of 0-4 strings');
  if (n.try !== undefined && typeof n.try !== 'string') err('"try" must be a string');

  if (!Array.isArray(n.segments) || !n.segments.length) err('"segments" must be a non-empty array');
  else {
    const { max, soft } = limits(path);
    let next = 1;
    n.segments.forEach((s, i) => {
      const w = `segment ${i}` + (obj(s) ? ` (${s.from}-${s.to})` : '');
      if (!obj(s)) return err(`${w}: not an object`);
      known(s, ['from', 'to', 'title', 'note', 'why', 'watch', 'go', 'lines'], w);
      if (!Number.isInteger(s.from) || !Number.isInteger(s.to)) return err(`${w}: "from" and "to" must be integers`);
      if (s.from !== next) err(`${w}: starts at ${s.from}, expected ${next} (${s.from > next ? 'gap' : 'overlap'})`);
      if (s.to < s.from) err(`${w}: "to" is before "from"`);
      next = s.to + 1;
      const len = s.to - s.from + 1;
      if (len > max) err(`${w}: ${len} lines, maximum is ${max}`);
      else if (len > soft) warnings.push(`${w}: ${len} lines, aim for ${soft} or fewer`);
      for (const k of ['title', 'note']) if (!str(s[k])) err(`${w}: "${k}" must be a non-empty string`);
      for (const k of ['why', 'watch', 'go']) if (s[k] !== undefined && typeof s[k] !== 'string') err(`${w}: "${k}" must be a string`);
      if (s.lines !== undefined) {
        if (!obj(s.lines)) err(`${w}: "lines" must be an object`);
        else for (const [k, v] of Object.entries(s.lines)) {
          if (!/^[1-9]\d*$/.test(k) || +k < s.from || +k > s.to) err(`${w}: "lines" key "${k}" is outside the segment`);
          if (!str(v)) err(`${w}: lines["${k}"] must be a non-empty string`);
        }
      }
    });
    if (next - 1 !== lineCount) err(`segments end at line ${next - 1}, the file has ${lineCount}`);
  }

  if (!Array.isArray(n.quiz)) err('"quiz" must be an array');
  else {
    n.quiz.forEach((q, i) => {
      const w = `quiz ${i}`;
      if (!obj(q)) return err(`${w}: not an object`);
      known(q, ['q', 'options', 'answer', 'why'], w);
      if (!str(q.q) || !str(q.why)) err(`${w}: "q" and "why" must be non-empty strings`);
      if (!Array.isArray(q.options) || q.options.length < 2 || !q.options.every(str)) err(`${w}: "options" must be 2 or more strings`);
      else if (!Number.isInteger(q.answer) || q.answer < 0 || q.answer >= q.options.length) err(`${w}: "answer" ${q.answer} is not a valid option index`);
    });
    const code = path.endsWith('.go') && !path.endsWith('_test.go');
    if (code && (n.quiz.length < 2 || n.quiz.length > 3)) warnings.push(`quiz has ${n.quiz.length} questions, code files should have 2-3`);
    if (!code && n.quiz.length > 1) warnings.push(`quiz has ${n.quiz.length} questions, expected 0-1`);
  }
  return { errors, warnings };
}

function main(args) {
  const all = listFiles();
  const paths = args.length ? args.map((a) => a.replace(/^\.\//, '').replace(ROOT + '/', '')) : all;
  let bad = 0, warned = 0;
  for (const p of paths) {
    if (!all.includes(p)) { console.error(`${p}: not a repository file the guide covers`); bad++; continue; }
    const file = join(HERE, 'notes', notesName(p));
    if (!existsSync(file)) { console.error(`${p}: missing notes file notes/${notesName(p)}`); bad++; continue; }
    const { errors, warnings } = validate(p, readFileSync(file, 'utf8'), splitLines(readSource(p)).length);
    for (const e of errors) console.error(`${p}: ${e}`);
    for (const w of warnings) console.warn(`${p}: warning: ${w}`);
    if (errors.length) bad++;
    warned += warnings.length;
  }
  console.log(`${paths.length - bad}/${paths.length} files OK, ${warned} warning(s)`);
  if (bad) process.exitCode = 1;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main(process.argv.slice(2));
