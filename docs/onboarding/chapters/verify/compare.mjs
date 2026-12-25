// Compares the JavaScript ports inside the chapters with the Go code.
// Usage: node docs/onboarding/chapters/verify/compare.mjs
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync, mkdtempSync, rmSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join, resolve } from 'node:path';
import { tmpdir } from 'node:os';
import { createHash } from 'node:crypto';

const here = dirname(fileURLToPath(import.meta.url));
const repo = resolve(here, '../../../..');
const chapter = f => readFileSync(join(here, '..', f), 'utf8');
// The ports sit between "BEGIN PORT name" and "END PORT name" in a chapter.
const port = (file, name) => chapter(file).split(`/* BEGIN PORT ${name} */`)[1].split(`/* END PORT ${name} */`)[0];
const load = (code, names) => new Function(code + `\nreturn {${names}};`)();
const A = load(port('05-money.html', 'amount'), 'parseAmount,add,sub,mul,div,percent,round,neg,cmp,str');
const S = load(port('06-canonical.html', 'serialize'), 'serialize,upper');
const H = load(port('06-canonical.html', 'sha256'), 'sha256');
// The receipts chapter carries its own copy: it must be the same code.
for (const name of ['serialize', 'sha256'])
  if (port('10-receipts.html', name) !== port('06-canonical.html', name)) throw new Error(name + ' differs in chapter 10');

const scratch = mkdtempSync(join(tmpdir(), 'eta-oracle-'));
writeFileSync(join(scratch, 'main.go'), readFileSync(join(here, 'oracle.go.txt')));
writeFileSync(join(scratch, 'go.mod'), `module oracle\n\ngo 1.26.0\n\nrequire github.com/i-ebraheem/go-eta v0.0.0\n\nreplace github.com/i-ebraheem/go-eta => ${repo}\n`);
execFileSync('go', ['build', '-mod=mod', '-o', 'oracle', '.'], { cwd: scratch, stdio: 'inherit' });
const go = reqs => execFileSync(join(scratch, 'oracle'), { input: reqs.map(r => JSON.stringify(r)).join('\n') + '\n', maxBuffer: 1 << 28 })
  .toString().trim().split('\n').map(l => JSON.parse(l));

let seed = 12345;
const rnd = n => { seed = (seed * 48271) % 2147483647; return seed % n; };
const pick = a => a[rnd(a.length)];
const digits = n => Array.from({ length: n }, () => rnd(10)).join('');
const number = () => {
  if (rnd(12) === 0) return pick(['', '-', '+', '1.', '.5', '1..2', 'abc', '1e', 'e5', '1e101', '1e-101', '1e+100', '0x10', ' 1', '1 ',
    '1,5', '--1', 'Infinity', 'NaN', '1e+5', '-0', '-0.000005', '0.000005', '0.0000049999', '92233720368547.75807',
    '92233720368547.75808', '-92233720368547.75807', '-92233720368547.75808', '92233720368547.758074', '92233720368547.758075', '9'.repeat(101)]);
  let s = pick(['', '', '-', '+']) + digits(1 + rnd(pick([1, 3, 6, 9, 14, 16])));
  if (rnd(2)) s += '.' + digits(1 + rnd(9));
  if (rnd(10) === 0) s += pick(['e', 'E']) + pick(['', '-', '+']) + rnd(12);
  return s;
};
const ops = ['add', 'sub', 'mul', 'div', 'percent', 'round', 'parse', 'cmp', 'chain'];
const reqs = Array.from({ length: 30000 }, () => ({ op: pick(ops), a: number(), b: number(), places: rnd(9) - 2 }));
const want = go(reqs);
let bad = 0, errs = 0, invalid = 0;
reqs.forEach((r, i) => {
  const a = A.parseAmount(r.a), b = A.parseAmount(r.b);
  let got;
  if (a.err || b.err) got = { out: `${a.err} ${b.err}`, err: true };
  else {
    const x = a.v, y = b.v;
    const out = {
      add: () => A.str(A.add(x, y)), sub: () => A.str(A.sub(x, y)), mul: () => A.str(A.mul(x, y)), div: () => A.str(A.div(x, y)),
      percent: () => A.str(A.percent(x, y)), round: () => A.str(A.round(x, r.places)), parse: () => A.str(x), cmp: () => String(A.cmp(x, y)),
      chain: () => A.str(A.round(A.neg(A.add(A.mul(x, y), x)), 2)),
    }[r.op]();
    got = { out, err: false };
  }
  if (got.err) errs++; else if (got.out === 'invalid') invalid++;
  if (got.out !== want[i].out || got.err !== want[i].err) { if (bad++ < 5) console.log('AMOUNT', r, 'js', got, 'go', want[i]); }
});
console.log(`amount: ${reqs.length} operations, ${bad} differences (${errs} parse errors, ${invalid} invalid results among them)`);

// Upper-casing, one code point at a time.
const table = [...go([{ op: 'upper' }])[0].out];
const goUp = new Map();
for (let i = 0; i < table.length; i += 2) goUp.set(table[i], table[i + 1]);
const upperDiff = [];
for (let c = 0; c < 0x20000; c++) {
  if (c >= 0xd800 && c <= 0xdfff) continue;
  const s = String.fromCodePoint(c);
  if (S.upper(s) !== (goUp.get(s) ?? s)) upperDiff.push(c.toString(16));
}
console.log(`upper: code points below U+20000 that differ: ${upperDiff.length} ${upperDiff.slice(0, 20).join(' ')}`);

const word = () => Array.from({ length: rnd(6) }, () => pick(['a', 'Z', '_', ' ', '"', '\\', '/', '\n', '\t', '\b', '\f', '\r', '\u0001', '\u001f', '\u007f',
  '<', '>', '&', '\u2028', '\u2029', 'é', 'ß', 'ſ', 'ع', 'ر', '€', '😀', 'ǅ', 'ı', 'signatures'])).join('');
const jsonString = s => rnd(5) ? JSON.stringify(s) : '"' + Array.from({ length: s.length }, (_, i) => '\\u' + s.charCodeAt(i).toString(16).padStart(4, '0')).join('') + '"';
const space = () => pick(['', '', '', ' ', '\n  ', '\t', '\r\n']);
const literal = () => pick(['0', '0.0', '-1.50', '12e3', '1E-7', '100000000000000000000', 'true', 'false', 'null', String(rnd(1000)), '-0', '3.14000']);
const value = d => {
  const k = rnd(d > 3 ? 2 : 6);
  if (k === 0) return jsonString(word());
  if (k === 1) return literal();
  if (k < 4) return '{' + Array.from({ length: rnd(5) }, () => space() + jsonString(rnd(8) ? word() : pick(['signatures', 'Signatures', 'SIGNATUREſ'])) + space() + ':' + space() + value(d + 1)).join(',') + space() + '}';
  return '[' + Array.from({ length: rnd(4) }, () => space() + value(d + 1)).join(',') + space() + ']';
};
const docs = [];
for (let i = 0; i < 6000; i++) {
  let s = space() + value(0) + space();
  if (rnd(8) === 0) { const at = rnd(s.length + 1); s = s.slice(0, at) + pick([',', '}', ']', '{', '"', 'x', '0', '.', ':', ' 1']) + s.slice(at + rnd(2)); }
  if (rnd(30) === 0) s = '\ufeff' + s;
  if (rnd(40) === 0) s = '{"a":"\\ud800x","b\\udc00":1}';
  docs.push(Buffer.from(s).toString());
}
const sdk = readFileSync(join(repo, 'testdata/one-doc.json'), 'utf8');
docs.push(sdk, readFileSync(join(repo, 'testdata/one-doc-I.json'), 'utf8'));
const got = go(docs.map(a => ({ op: 'serialize', a })));
let sbad = 0, rejected = 0;
docs.forEach((d, i) => {
  let out = '', err = false;
  try { out = S.serialize(d); } catch { err = true; }
  if (err) rejected++;
  if (err !== got[i].err || (!err && out !== got[i].out)) { if (sbad++ < 5) console.log('SERIALIZE', JSON.stringify(d), '\n js', err, out, '\n go', got[i]); }
});
console.log(`serialize: ${docs.length} documents (${rejected} refused by both or one), ${sbad} differences`);

const canonical = S.serialize(sdk);
const expected = readFileSync(join(repo, 'testdata/one-doc-serialized.txt'), 'utf8');
const hash = H.sha256(canonical);
console.log(`SDK sample: equals one-doc-serialized.txt byte for byte: ${canonical === expected}; sha256 ${hash}`);
let hbad = 0;
for (let n = 0; n < 700; n++) {
  const s = Array.from({ length: n }, () => pick(['a', ' ', 'é', 'ع', '😀', '"'])).join('');
  if (H.sha256(s) !== createHash('sha256').update(s).digest('hex')) hbad++;
}
console.log(`sha256: 700 strings against node:crypto, ${hbad} differences`);
rmSync(scratch, { recursive: true, force: true });
process.exit(bad || sbad || hbad || upperDiff.length || canonical !== expected ? 1 : 0);
