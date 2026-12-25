(() => {
'use strict';
const D = JSON.parse(document.getElementById('guide-data').textContent);
const FILES = D.files, F = new Map(FILES.map((f, i) => [f.path, Object.assign(f, { i })]));
const CH = D.chapters, TERMS = new Map(D.glossary.map(t => [t.id, t]));
const LINES = [['core', 'Core', 'amounts, text, errors, client'], ['invoice', 'Invoice', 'signing and e-invoices'], ['receipt', 'Receipt', 'e-receipts and taxes'],
  ['queue', 'Queue', 'sending and follow-up'], ['ref', 'Reference', 'codes, types, rules, messages'], ['tools', 'Tools', 'tests, setup and repo files']];
const LN = Object.fromEntries(LINES.map(l => [l[0], l[1]]));
const main = document.getElementById('main'), tip = document.getElementById('tip'), pop = document.getElementById('pop');
const $ = (s, el = document) => el.querySelector(s), $$ = (s, el = document) => [...el.querySelectorAll(s)];
const esc = s => String(s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const href = p => '#/read/' + p.split('/').map(encodeURIComponent).join('/');
const base = p => p.split('/').pop();

/* ---------- storage ---------- */
const KEY = 'go-eta-guide:v1';
const blank = () => ({ visited: {}, done: {}, segs: {}, quiz: {}, chapters: {}, last: '' });
let S = blank();
try { Object.assign(S, JSON.parse(localStorage.getItem(KEY)) || {}); } catch (e) { /* private mode or bad data */ }
const save = () => { try { localStorage.setItem(KEY, JSON.stringify(S)); } catch (e) { /* keep in memory */ } };
const doneCount = list => list.filter(f => S.done[f.path]).length;

/* ---------- text ---------- */
const TERMRE = (() => {
  const map = new Map();
  for (const t of D.glossary) if (t.auto !== false) for (const a of [t.term, ...(t.aliases || [])]) map.set(a.toLowerCase(), t.id);
  const alt = [...map.keys()].sort((a, b) => b.length - a.length).map(a => a.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return { map, re: alt.length ? new RegExp('(?<![\\w\\-./])(' + alt.join('|') + ')(?![\\w\\-]|[./]\\w)', 'gi') : null };
})();
const inline = s => esc(s).split(/(`[^`]*`)/).map(p => p.length > 1 && p[0] === '`' && p.endsWith('`') ? `<code>${p.slice(1, -1)}</code>` : p.replace(/\*\*([\s\S]+?)\*\*/g, '<b>$1</b>')).join('');
/** notes markdown: code, bold, paragraphs; first use of a glossary term becomes a popover button */
function md(s, seen) {
  if (!s) return '';
  let html = String(s).split(/\n\s*\n/).map(p => `<p>${inline(p)}</p>`).join('');
  if (seen && TERMRE.re) {
    let inCode = 0;
    html = html.split(/(<[^>]+>)/).map(part => {
      if (part[0] === '<') { if (part === '<code>') inCode = 1; if (part === '</code>') inCode = 0; return part; }
      return inCode ? part : part.replace(TERMRE.re, m => {
        const id = TERMRE.map.get(m.toLowerCase());
        if (!id || seen.has(id)) return m;
        seen.add(id);
        return `<button type="button" class="term" data-term="${id}">${m}</button>`;
      });
    }).join('');
  }
  return html;
}

/* ---------- highlighter ---------- */
const KW = new Set('break default func interface select case defer go map struct chan else goto package switch const fallthrough if range type continue for import return var'.split(' '));
const TY = new Set('any bool byte comparable complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr true false nil iota append cap clear close copy delete len make max min new panic print println recover'.split(' '));
const RULES = {
  go: [['c', /\/\/[^\n]*/y], ['c', /\/\*[\s\S]*?(?:\*\/|$)/y], ['s', /"(?:\\.|[^"\\\n])*"?/y], ['s', /`[^`]*`?/y], ['s', /'(?:\\.|[^'\\\n])*'?/y],
    ['n', /0[xXbBoO][\da-fA-F_]+|\d[\d_]*(?:\.\d*)?(?:[eE][+-]?\d+)?i?/y], ['id', /[\p{L}_][\p{L}\p{N}_]*/uy]],
  json: [['a', /"(?:\\.|[^"\\\n])*"(?=\s*:)/y], ['s', /"(?:\\.|[^"\\\n])*"?/y], ['n', /-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/y], ['k', /true|false|null/y]],
  yaml: [['c', /(?<![^\s])#[^\n]*/y], ['a', /(?<=^[ \t]*(?:- )?)[\w.$\/-]+(?=:(?:\s|$))/my], ['s', /"(?:\\.|[^"\\\n])*"|'[^'\n]*'/y], ['n', /(?<![\w.])\d+(?![\w.])/y]],
  md: [['md-fence', /(?<![^\n])```[\s\S]*?(?:\n```|$)/y], ['h', /(?<![^\n])#{1,6} [^\n]*/y], ['s', /`[^`\n]+`/y], ['a', /\[[^\]\n]*\]\([^)\n]*\)/y], ['k', /\*\*[^*\n]+\*\*/y]],
  mod: [['c', /\/\/[^\n]*/y], ['k', /(?<![^\n])(?:module|go|require|toolchain|replace|exclude)\b/y], ['n', /v\d[\w.+-]*/y]],
  plain: [['c', /(?<![^\n])#[^\n]*/y]],
};
RULES.tmpl = [['k', /\{\{[\s\S]*?\}\}/y], ...RULES.go];
const langOf = p => /\.(go|go\.txt)$|_(store|test)\.go\.txt$/.test(p) ? 'go' : p.endsWith('.tmpl') ? 'tmpl' : p.endsWith('.json') ? 'json' : /\.ya?ml$/.test(p) ? 'yaml' : p.endsWith('.md') ? 'md' : /go\.(mod|sum)$/.test(p) ? 'mod' : 'plain';
function tokens(text, lang) {
  const rules = RULES[lang], out = [];
  let i = 0, plain = '';
  const flush = () => { if (plain) out.push(['', plain]); plain = ''; };
  scan: while (i < text.length) {
    for (const [cls, re] of rules) {
      re.lastIndex = i;
      const m = re.exec(text);
      if (!m || !m[0]) continue;
      let c = cls;
      if (cls === 'id') c = KW.has(m[0]) ? 'k' : TY.has(m[0]) ? 't' : text[re.lastIndex] === '(' || text[re.lastIndex] === '[' && /func\s+$/.test(text.slice(Math.max(0, i - 6), i)) ? 'f' : '';
      flush();
      if (cls === 'md-fence') {
        const open = /^```(\w*)[^\n]*\n?/.exec(m[0]), close = /\n```$/.exec(m[0]);
        const body = m[0].slice(open[0].length, close ? -4 : undefined);
        out.push(['c', open[0]]);
        if (open[1] === 'go') out.push(...tokens(body, 'go')); else out.push(['', body]);
        if (close) out.push(['c', close[0]]);
      } else out.push([c, m[0]]);
      i = re.lastIndex;
      continue scan;
    }
    plain += text[i++];
  }
  flush();
  return out;
}
/** one HTML string per source line; tokens that span lines are reopened on each */
function highlight(path, src) {
  src = src.replace(/\r/g, '');
  const lines = [''];
  for (const [c, t] of tokens(src, langOf(path))) t.split('\n').forEach((part, k) => {
    if (k) lines.push('');
    if (part) lines[lines.length - 1] += c ? `<span class="tk-${c}">${esc(part)}</span>` : esc(part);
  });
  if (lines.length > 1 && src.endsWith('\n')) lines.pop();
  return lines;
}
window.GuideHighlight = highlight;

/* ---------- shell behaviour ---------- */
let view = null; // {kind, keys(e), leave()}
const THEMES = ['auto', 'light', 'dark'];
let theme = document.documentElement.dataset.theme || 'auto';
function setTheme(t) {
  theme = t;
  if (t === 'auto') delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = t;
  try { localStorage.setItem('go-eta-guide:theme', t); } catch (e) { /* ignore */ }
  $('#themeName').textContent = t[0].toUpperCase() + t.slice(1);
  $('#themeBtn').setAttribute('aria-label', 'Theme: ' + t + '. Switch theme');
}
const nextTheme = () => setTheme(THEMES[(THEMES.indexOf(theme) + 1) % 3]);
setTheme(theme);
$('#themeBtn').onclick = nextTheme;
$('#helpBtn').onclick = () => $('#help').showModal();
$('#searchBtn').onclick = () => goSearch();
let beforeSearch = '#/';
const goSearch = () => { if (location.hash.startsWith('#/search')) return $('#q')?.focus(); beforeSearch = location.hash || '#/'; location.hash = '#/search'; };
$('#resetDlg').addEventListener('close', e => { if (e.target.returnValue === 'yes') { S = blank(); save(); render(); } e.target.returnValue = ''; });
$('.skip').addEventListener('click', e => { e.preventDefault(); main.focus(); });

let popFrom = null;
function closePop(refocus) { if (pop.hidden) return; pop.hidden = true; popFrom?.setAttribute('aria-expanded', 'false'); if (refocus) popFrom?.focus(); popFrom = null; }
function openPop(btn) {
  const t = TERMS.get(btn.dataset.term);
  if (popFrom === btn) return closePop();
  closePop();
  popFrom = btn;
  btn.setAttribute('aria-expanded', 'true');
  pop.innerHTML = t ? `<h3>${esc(t.term)}</h3>${md(t.def)}<a href="#/glossary?t=${t.id}">Open the glossary</a>` : `<p>No glossary entry for <code>${esc(btn.dataset.term)}</code> yet.</p>`;
  pop.hidden = false;
  const r = btn.getBoundingClientRect(), w = pop.offsetWidth, h = pop.offsetHeight, vw = document.documentElement.clientWidth;
  pop.style.left = Math.max(10, Math.min(r.left, vw - w - 10)) + scrollX + 'px';
  pop.style.top = (r.bottom + h + 12 > innerHeight && r.top > h + 70 ? r.top - h - 8 : r.bottom + 8) + scrollY + 'px';
}
document.addEventListener('click', e => {
  const term = e.target.closest('.term[data-term]');
  if (term) { e.preventDefault(); return openPop(term); }
  if (!pop.contains(e.target) || e.target.closest('a')) closePop();
});

function showTip(el, x, y) {
  tip.innerHTML = el.dataset.tip;
  tip.hidden = false;
  const w = tip.offsetWidth, h = tip.offsetHeight;
  tip.style.left = Math.max(8, Math.min(x - w / 2, document.documentElement.clientWidth - w - 8)) + 'px';
  tip.style.top = (y - h - 14 < 64 ? y + 20 : y - h - 14) + 'px';
}
document.addEventListener('pointerover', e => { const el = e.target.closest?.('[data-tip]'); if (el) { const r = el.querySelector('.dot').getBoundingClientRect(); showTip(el, r.x + r.width / 2, r.y); } });
document.addEventListener('pointerout', e => { if (e.target.closest?.('[data-tip]')) tip.hidden = true; });
document.addEventListener('focusin', e => { const el = e.target.closest?.('[data-tip]'); if (el) { const r = el.querySelector('.dot').getBoundingClientRect(); showTip(el, r.x + r.width / 2, r.y); } else tip.hidden = true; });
addEventListener('scroll', () => { // keyboard focus scrolls the station into view: keep its label
  const el = document.activeElement?.closest?.('[data-tip]');
  if (el) { const r = el.querySelector('.dot').getBoundingClientRect(); showTip(el, r.x + r.width / 2, r.y); } else tip.hidden = true;
}, { passive: true });

document.addEventListener('keydown', e => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); return goSearch(); }
  if (e.key === 'Escape') { if (!pop.hidden) return closePop(true); tip.hidden = true; if (view?.kind === 'search') location.hash = beforeSearch; return; }
  if (e.ctrlKey || e.metaKey || e.altKey || document.querySelector('dialog[open]')) return;
  if (/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName) || e.target.isContentEditable) return;
  const k = e.key;
  if (k === '/') { e.preventDefault(); goSearch(); }
  else if (k === '?') $('#help').showModal();
  else if (k === 't') nextTheme();
  else if (k === 'h') location.hash = '#/';
  else view?.keys?.(e);
});

/* ---------- home ---------- */
// station: path, x, y, label position (-1 above, 1 below, 'r' right), label
const MAP = (() => {
  const s = [];
  const at = (y, x, path, pos, name) => s.push({ x, y, path, pos, name: name || base(path).replace(/\.go$/, '') });
  // core
  at(430, 110, 'amount.go', -1); at(430, 260, 'errors.go', 1); at(430, 410, 'serialize.go', -1); at(430, 590, 'client.go', 'r');
  // invoice
  [['signer/signer.go', 80], ['signer/token.go', 165], ['signer/pkcs12.go', 250], ['signer/select.go', 335], ['signer/winstore_windows.go', 430, 'winstore_win'], ['signer/winstore_other.go', 525, 'winstore_other'],
    ['cades/cades.go', 690], ['invoice/document.go', 790], ['invoice/build.go', 890], ['invoice/sign.go', 980], ['invoice/api.go', 1070], ['invoice/transport.go', 1220]]
    .forEach(([p, x, n], i) => at(270, x, p, p === 'invoice/transport.go' ? 'r' : (i < 6 ? i : i - 1) % 2 ? 1 : -1, n)); // labels alternate; winstore_other and cades share a side
  at(370, 1220, 'queue/queue.go', 'r'); at(480, 1220, 'queue/runner.go', 'r');
  [['internal/taxcalc/taxcalc.go', 720], ['receipt/document.go', 825], ['receipt/build.go', 920], ['receipt/uuid.go', 1010], ['receipt/api.go', 1100], ['receipt/transport.go', 1220]]
    .forEach(([p, x], i) => at(590, x, p, p === 'receipt/transport.go' ? 'r' : i % 2 ? -1 : 1));
  [['codes/codes.go', 690], ['codes/api.go', 785, 'codes/api'], ['codes/lists/lists.go', 880], ['doctypes/doctypes.go', 980], ['taxrules/taxrules.go', 1085], ['messages/messages.go', 1190], ['messages/signature.go', 1290]]
    .forEach(([p, x, n], i) => at(115, x, p, i % 2 ? 1 : -1, n));
  [['go.mod', 90], ['etatest/fake.go', 590], ['etatest/receipts.go', 680, 'receipts'], ['etatest/cert.go', 760], ['cmd/eta-init/main.go', 840, 'eta-init'],
    ['cmd/eta-init/templates/port.go.tmpl', 930, 'port.tmpl'], ['cmd/eta-init/templates/eta_on.go.tmpl', 1020, 'eta_on.tmpl'], ['cmd/eta-init/templates/eta_off.go.tmpl', 1110, 'eta_off.tmpl'],
    ['cmd/eta-init/templates/store_on.go.tmpl', 1200, 'store_on.tmpl'], ['README.md', 1280, 'README'], ['.github/workflows/ci.yml', 1350, 'CI']]
    .forEach(([p, x, n], i) => at(725, x, p, i % 2 ? 1 : -1, n));
  return s;
})();
const INTER = new Set(['client.go', 'invoice/transport.go', 'receipt/transport.go', 'internal/taxcalc/taxcalc.go', 'cades/cades.go', 'etatest/fake.go', 'invoice/build.go']);
const ROUTES = [
  ['core', 'M110 430 H590'],
  ['invoice', 'M80 270 H1220'],
  ['ref', 'M590 430 V165 L640 115 H1290'],
  ['receipt', 'M590 430 L750 590 H1220'],
  ['queue', 'M1220 270 V590'],
  ['tools', 'M90 725 H1350'],
];
const tipFor = f => esc(`<b>${esc(f.path)}</b>${f.notes ? esc(f.notes.title) : 'Notes not written yet'} <span>${S.done[f.path] ? '· understood' : S.visited[f.path] ? '· visited' : ''}</span>`);
const stCls = f => (S.visited[f.path] ? ' visited' : '') + (S.done[f.path] ? ' done' : '');
function station(f, x, y, pos, name, r, side) {
  const t = side ? '' : pos === 'r' ? `<text x="${x + 20}" y="${y + 5}">${esc(name)}</text>` : `<text x="${x}" y="${y + (pos < 0 ? -21 : 33)}" text-anchor="middle">${esc(name)}</text>`;
  const tick = !side && S.done[f.path] ? `<path class="tick" d="M${x - 4} ${y}l3 3 5-6"/>` : '';
  return `<a class="st${side ? ' side' : ''}${!side && INTER.has(f.path) ? ' inter' : ''}${stCls(f)}" data-line="${f.line}" href="${href(f.path)}" data-tip="${tipFor(f)}" aria-label="${esc(f.path + (S.done[f.path] ? ', understood' : S.visited[f.path] ? ', visited' : ''))}">
    <circle cx="${x}" cy="${y}" r="${side ? 8 : 16}" fill="transparent"/><circle class="dot" cx="${x}" cy="${y}" r="${r}"/>${tick}${t}</a>`;
}
const sideOf = p => FILES.filter(f => f.parent === p);
function mapSVG() {
  const onMap = MAP.filter(m => F.has(m.path));
  let h = `<svg viewBox="0 62 1400 730" role="group" aria-label="Map of the repository: six lines, one station per file">`;
  for (const [l, d] of ROUTES) h += `<path class="route" data-line="${l}" d="${d}"/>`;
  h += `<path class="walk" d="M720 590 V385 L890 270"/><path class="walk" d="M590 430 V725"/>`;
  const zone = (x, y, t, a = 'middle') => `<text class="zone" x="${x}" y="${y}" text-anchor="${a}">${t}</text>`;
  const tag = (x, y, line, t, a = 'start') => `<g data-line="${line}" transform="translate(${x} ${y})"><rect x="${a === 'end' ? -112 : 0}" y="-14" width="112" height="22" rx="11" style="fill:var(--line)"/><text class="linename" x="${a === 'end' ? -56 : 56}" y="1.5" text-anchor="middle" style="fill:var(--surface)">${t}</text></g>`;
  h += tag(62, 370, 'core', 'CORE') + tag(62, 214, 'invoice', 'INVOICE') + tag(520, 105, 'ref', 'REFERENCE', 'start') + tag(1010, 650, 'receipt', 'RECEIPT') + tag(1245, 425, 'queue', 'QUEUE') + tag(62, 675, 'tools', 'TOOLS');
  h += zone(280, 325, 'PACKAGE SIGNER') + zone(690, 325, 'CADES') + zone(1030, 325, 'INVOICE') + zone(940, 650, 'RECEIPT', 'end') + zone(1208, 430, 'QUEUE', 'end') + zone(680, 775, 'ETATEST') + zone(1070, 775, 'CMD/ETA-INIT') + zone(734, 460, 'imports', 'start') + zone(602, 660, 'fakes ETA for tests', 'start');
  for (const m of onMap) {
    const f = F.get(m.path);
    // side stops sit on the far side of the label
    const side = sideOf(m.path), per = 5;
    side.forEach((sf, k) => {
      const row = Math.floor(k / per), n = Math.min(per, side.length - row * per), col = k % per;
      const dir = m.pos === 'r' ? 0 : -m.pos;
      let sx = m.pos === 'r' ? m.x - 28 - col * 14 : m.x + (col - (n - 1) / 2) * 15;
      let sy = m.pos === 'r' ? m.y + 22 + row * 14 : m.y + dir * (27 + row * 15);
      if (m.path === 'internal/taxcalc/taxcalc.go') { sx = m.x - 30 - k * 14; sy = m.y; }
      h += station(sf, sx, sy, 0, '', 4.5, true);
    });
    h += station(f, m.x, m.y, m.pos, m.name, INTER.has(m.path) ? 12 : 9);
  }
  return h + '</svg>';
}
function verticalMap() {
  return `<div class="vmap">` + LINES.map(([id, name, what]) => `<section class="vline" data-line="${id}"><h3><span class="cap"></span>${name} line <span class="muted" style="font-weight:350;font-size:.85em">${what}</span></h3><ol>` +
    MAP.filter(m => F.get(m.path)?.line === id).map(m => {
      const f = F.get(m.path), side = sideOf(m.path);
      return `<li><a class="vst${INTER.has(m.path) ? ' inter' : ''}${stCls(f)}" href="${href(f.path)}">${esc(f.path)}<small>${esc(f.notes?.title || '')}</small></a>${side.length ? `<div class="chips">${side.map(chip).join('')}</div>` : ''}</li>`;
    }).join('') + '</ol></section>').join('') + '</div>';
}
const chip = f => `<a class="chip${stCls(f)}" data-line="${f.line}" href="${href(f.path)}">${esc(base(f.path))}</a>`;
function renderHome() {
  const total = FILES.length, done = doneCount(FILES), read = CH.filter(c => S.chapters[c.id]).length;
  const cont = S.last && S.last !== '#/' ? S.last : '';
  const hours = Math.max(1, Math.round(CH.reduce((a, c) => a + (c.minutes || 0), 0) / 60));
  main.innerHTML = `<div class="wrap">
  <section class="hero">
    <div>
      <div class="eyebrow">A newcomer's line-by-line guide</div>
      <h1>Ride go-eta,<br>one station at a time.</h1>
      <p class="lede">This repository is a Go library that sends invoices and receipts to the Egyptian Tax Authority (ETA). You do not need to know any of that yet. Every file is a station, every family of packages is a line, and every line of code has someone beside you explaining what it is for.</p>
      <p class="muted">Read the concept chapters first, then ride the stations in order. Good to know from day one: this code has been tested against fakes and SDK samples only, never against the real ETA.</p>
      <div class="row">
        ${cont ? `<a class="btn" href="${esc(cont)}">Continue where you left off</a>` : ''}
        ${CH.length ? `<a class="btn${cont ? ' ghost' : ''}" href="#/learn/${CH[0].id}">Start here: chapter 1</a>` : ''}
        <a class="btn${cont || CH.length ? ' ghost' : ''}" href="${href(FILES[0].path)}">Go straight to the code</a>
      </div>
      ${CH.length ? `<p class="muted" style="margin:12px 0 0">The ${CH.length} chapters take about ${hours} hour${hours === 1 ? '' : 's'} to read.</p>` : ''}
    </div>
    <div class="progressbox">
      <div class="eyebrow">Your journey</div>
      <div><span class="bignum">${done}</span> of ${total} stations understood</div>
      <ul class="legend">${LINES.map(([id, name]) => {
        const l = FILES.filter(f => f.line === id), d = doneCount(l);
        return l.length ? `<li data-line="${id}"><a href="${href((l.find(f => !S.done[f.path]) || l[0]).path)}" title="Go to the next station of this line"><span class="bullet">${name}</span><span class="meter"><i style="width:${100 * d / l.length}%"></i></span><span class="n">${d}/${l.length}</span></a></li>` : '';
      }).join('')}</ul>
      <div class="row"><span class="muted">${read} of ${CH.length} chapters read</span><button type="button" class="btn ghost small" id="reset" style="margin-left:auto">Reset progress</button></div>
    </div>
  </section>
  <h2 class="eyebrow" style="margin:0 0 8px">The network map</h2>
  <div class="mapframe wide">${mapSVG()}</div>
  <div class="mapkey"><span><i></i>station (a file)</span><span><i class="f"></i>visited</span><span><i class="s"></i>side stop: its tests or data</span><span><i class="w"></i>walking transfer</span></div>
  ${verticalMap()}
  </div>`;
  $('#reset').onclick = () => $('#resetDlg').showModal();
  return { kind: 'home' };
}

/* ---------- learn ---------- */
const store = document.getElementById('chapterStore');
const hook = (id, fn, el) => { try { window.GuideChapters[id]?.[fn]?.(el); } catch (e) { console.error('chapter ' + id + ' ' + fn, e); } };
function renderLearn(id) {
  if (!CH.length) { main.innerHTML = `<div class="narrow"><h1>Learn</h1><p>The concept chapters are not in this build yet.</p></div>`; return { kind: 'learn' }; }
  let i = CH.findIndex(c => c.id === id);
  if (i < 0) i = Math.max(0, CH.findIndex(c => !S.chapters[c.id]));
  const c = CH[i], prev = CH[i - 1], next = CH[i + 1];
  main.innerHTML = `<div class="learn" data-line="${c.line}">
    <ol class="toc" aria-label="Chapters">${CH.map((x, k) => `<li data-line="${x.line}"><a href="#/learn/${x.id}" class="${S.chapters[x.id] ? 'visited' : ''}"${k === i ? ' aria-current="page"' : ''}><span>${esc(x.title)}<small>${x.minutes || '?'} min</small></span></a></li>`).join('')}</ol>
    <div style="min-width:0"><div class="chapter"><span class="bullet">Chapter ${i + 1} of ${CH.length}</span></div><div id="chapterSlot" style="margin-top:14px"></div>
    <nav class="chapnav" aria-label="Chapter navigation">
      ${prev ? `<a class="btn ghost" href="#/learn/${prev.id}">Previous: ${esc(prev.title)}</a>` : '<span></span>'}
      ${next ? `<a class="btn" id="chNext" href="#/learn/${next.id}">Next: ${esc(next.title)}</a>` : `<a class="btn" id="chNext" href="${href(FILES[0].path)}">Board at station 1</a>`}
    </nav></div></div>`;
  const el = document.getElementById('ch-' + c.id), slot = $('#chapterSlot');
  if (el) { slot.append(el); hook(c.id, 'mount', el); }
  $('#chNext').addEventListener('click', () => { S.chapters[c.id] = 1; save(); });
  const seenAt = () => { if (!S.chapters[c.id] && innerHeight + scrollY >= document.body.scrollHeight - 120) { S.chapters[c.id] = 1; save(); $(`.toc a[href="#/learn/${c.id}"]`)?.classList.add('visited'); } };
  addEventListener('scroll', seenAt, { passive: true });
  $('.toc [aria-current]')?.scrollIntoView({ block: 'nearest' });
  return {
    kind: 'learn',
    keys: e => { if (e.key === 'n' && next) { S.chapters[c.id] = 1; save(); location.hash = '#/learn/' + next.id; } if (e.key === 'p' && prev) location.hash = '#/learn/' + prev.id; },
    leave: () => { removeEventListener('scroll', seenAt); if (el) { hook(c.id, 'unmount', el); store.append(el); } },
  };
}

/* ---------- reader ---------- */
function noteHTML(seg, i, n, seen) {
  const box = (cls, title, text) => text ? `<div class="nb ${cls}"><h4>${title}</h4>${md(text, seen)}</div>` : '';
  const lines = Object.entries(seg.lines || {}).sort((a, b) => a[0] - b[0]);
  return `<h2>${inline(seg.title)}</h2>${md(seg.note, seen)}${box('why', 'Why it is this way', seg.why)}${box('watch', 'Watch out', seg.watch)}${box('go', 'Go corner', seg.go)}
    ${lines.length ? `<h4 class="eyebrow" style="margin:16px 0 0">Line by line</h4><ul class="lbl">${lines.map(([l, t]) => `<li><button type="button" data-goline="${l}" aria-pressed="false"><b>${l}</b><span>${inline(t)}</span></button></li>`).join('')}</ul>` : ''}`;
}
function renderRead(path, q) {
  const f = F.get(path);
  if (!f) { main.innerHTML = `<div class="narrow"><h1>No such station</h1><p><code>${esc(path)}</code> is not on the map. <a href="#/">Back to the map</a></p></div>`; return {}; }
  S.visited[path] = 1; save();
  const code = highlight(path, f.src), N = f.notes;
  const segs = N?.segments?.length ? N.segments : [{ from: 1, to: code.length, title: base(path), note: 'The notes for this file are not written yet. The source is here in full.' }];
  const remarks = {};
  for (const s of segs) Object.assign(remarks, s.lines);
  const understood = new Set(S.segs[path] || []);
  const parent = f.parent ? F.get(f.parent) : f;
  const family = [parent, ...sideOf(parent.path)].filter(Boolean);
  const prev = FILES[f.i - 1], next = FILES[f.i + 1];
  const headSeen = new Set();
  const row = n => `<div class="ln${remarks[n] ? ' has' : ''}" id="L${n}" data-n="${n}">${remarks[n] ? `<button type="button" class="no" aria-label="Line ${n}, has a remark">${n}</button>` : `<span class="no">${n}</span>`}<code class="src">${code[n - 1] || ' '}</code></div>`;
  let covered = 0;
  const body = segs.map((s, i) => {
    let rows = '';
    const to = i === segs.length - 1 ? code.length : Math.min(s.to, code.length); // never hide source, even if notes are off
    for (let n = covered + 1; n <= to; n++) rows += row(n);
    covered = Math.max(covered, to);
    return `<section class="seg" data-i="${i}" aria-label="Segment ${i + 1}: ${esc(s.title)}">
      <button type="button" class="seghead"><i>${i + 1}</i>${inline(s.title)}</button>${rows}
      <div class="inline-note">${noteHTML(s, i, segs.length, new Set())}<button type="button" class="btn ghost small mark" data-i="${i}"></button></div></section>`;
  }).join('');
  main.innerHTML = `<article data-line="${f.line}">
    <header class="shead">
      <div>
        <div class="row"><span class="bullet">${LN[f.line]} line</span><span class="eyebrow">Station ${f.i + 1} of ${FILES.length} · ${code.length} lines</span></div>
        <h1>${N ? inline(N.title) : esc(base(path))}</h1>
        <div class="path">${esc(path)}</div>
        ${N ? md(N.summary, headSeen) : ''}
        <div class="row"><button type="button" class="btn small ghost" id="fileDone"></button></div>
      </div>
      <div class="before">
        ${N?.before?.length ? `<div class="eyebrow">Know this before boarding</div><ul>${N.before.map(b => `<li>${md(b, headSeen).replace(/^<p>|<\/p>$/g, '')}</li>`).join('')}</ul>` : ''}
        ${family.length > 1 ? `<div class="eyebrow" style="margin-top:12px">At this interchange</div><div class="chips">${family.map(x => chip(x).replace('class="chip', x === f ? 'aria-current="page" class="chip' : 'class="chip')).join('')}</div>` : ''}
      </div>
    </header>
    <div class="reader">
      <div class="codecol">${body}</div>
      <aside class="notecol" aria-label="Notes for the current segment">
        <div class="notenav"><span class="pos" aria-live="polite"></span>
          <button type="button" class="btn ghost small" id="kBtn" aria-label="Previous segment (k)">k &#8593;</button>
          <button type="button" class="btn ghost small" id="jBtn" aria-label="Next segment (j)">j &#8595;</button>
          <button type="button" class="btn ghost small mark" id="sideMark"></button></div>
        <div class="notebody" tabindex="0"></div>
      </aside>
    </div>
    <div class="after">
      ${N?.quiz?.length ? `<section class="panel" id="quiz"><h2 style="margin-top:0">Ticket check</h2>${N.quiz.map((x, i) => `<fieldset class="quizq" data-q="${i}"><legend>${inline(x.q)}</legend>${x.options.map((o, k) => `<button type="button" class="opt" data-k="${k}">${inline(o)}</button>`).join('')}<div class="answer" aria-live="polite"></div></fieldset>`).join('')}</section>` : ''}
      ${N?.try ? `<section class="panel" id="try"><h2 style="margin-top:0">Try it</h2>${tryHTML(N.try)}<button type="button" class="btn small ghost" id="copyTry">Copy command</button></section>` : ''}
      <nav class="next" aria-label="Stations">
        ${prev ? `<a class="nextcard" data-line="${prev.line}" href="${href(prev.path)}"><span class="eyebrow">Previous station</span><b>${esc(prev.path)}</b></a>` : ''}
        ${next ? `<a class="nextcard fwd" data-line="${next.line}" href="${href(next.path)}"><span class="eyebrow">Next station</span><b>${esc(next.path)}</b></a>` : `<a class="nextcard fwd" href="#/"><span class="eyebrow">End of the line</span><b>Back to the map</b></a>`}
      </nav>
    </div></article>`;

  const els = $$('.seg'), panel = $('.notebody'), pos = $('.pos'), col = $('.codecol');
  let active = -1, sel = 0, skipScroll = 0;
  const wide = () => matchMedia('(min-width: 901px)').matches;
  const paintMarks = () => {
    els.forEach((el, i) => el.classList.toggle('understood', understood.has(i)));
    $$('.mark').forEach(b => {
      const i = b.id === 'sideMark' ? Math.max(0, active) : +b.dataset.i, on = understood.has(i);
      b.setAttribute('aria-pressed', on); b.textContent = on ? 'Understood' : 'Got it';
    });
    const d = !!S.done[path], fb = $('#fileDone');
    fb.setAttribute('aria-pressed', d); fb.textContent = d ? 'Station understood' : `Mark station as understood (${understood.size}/${segs.length} segments)`;
    if (active >= 0) pos.textContent = `Segment ${active + 1}/${segs.length} · lines ${segs[active].from}-${segs[active].to}`;
  };
  const paintPanel = () => {
    const s = segs[active];
    const rm = sel && sel >= s.from && sel <= s.to;
    panel.innerHTML = (sel && rm ? `<div class="nb line"><h4>Line ${sel}</h4><p>${remarks[sel] ? inline(remarks[sel]) : 'No separate remark for this line. The note below covers it.'}</p></div>` : '') + noteHTML(s, active, segs.length, new Set());
    $$('.lbl button', panel).forEach(b => b.setAttribute('aria-pressed', +b.dataset.goline === sel));
    panel.scrollTop = 0;
  };
  const activate = i => {
    i = Math.max(0, Math.min(segs.length - 1, i));
    if (i === active) return false;
    els[active]?.classList.remove('active');
    active = i; els[i].classList.add('active');
    paintPanel(); paintMarks();
    return true;
  };
  const headerH = () => $('.top').offsetHeight;
  const jumpTo = (el, offset) => {
    skipScroll = performance.now() + 120;
    scrollTo({ top: el.getBoundingClientRect().top + scrollY - headerH() - offset, behavior: 'instant' });
  };
  const step = d => { sel = 0; $$('.ln.sel').forEach(x => x.classList.remove('sel')); $$('.lineinline').forEach(x => x.remove()); const i = Math.max(0, Math.min(segs.length - 1, active + d)); if (!activate(i)) paintPanel(); jumpTo(els[i], 14); };
  const select = (n, scroll) => {
    const el = document.getElementById('L' + n);
    if (!el) return;
    $$('.ln.sel').forEach(x => x.classList.remove('sel')); $$('.lineinline').forEach(x => x.remove());
    el.classList.add('sel'); sel = n;
    const i = +el.closest('.seg').dataset.i;
    if (!activate(i)) paintPanel();
    if (remarks[n]) el.insertAdjacentHTML('afterend', `<div class="lineinline" role="note"><b>Line ${n}.</b> ${inline(remarks[n])}</div>`);
    if (scroll) jumpTo(el, Math.round(innerHeight * 0.22));
    history.replaceState(null, '', `${href(path)}?L=${n}`);
    S.last = location.hash; save();
  };
  const onScroll = () => {
    if (performance.now() < skipScroll) return;
    const h = innerHeight, bottom = col.getBoundingClientRect().bottom;
    const line = headerH() + h * 0.25 + Math.max(0, h * 0.92 - bottom);
    let i = 0;
    while (i < els.length - 1 && els[i + 1].getBoundingClientRect().top <= line) i++;
    if (wide()) activate(i);
  };
  const toggle = i => {
    understood.has(i) ? understood.delete(i) : understood.add(i);
    S.segs[path] = [...understood];
    if (understood.size === segs.length) S.done[path] = 1; else delete S.done[path];
    save(); paintMarks();
  };
  col.addEventListener('click', e => {
    if (e.target.closest('.term,a')) return;
    const lb = e.target.closest('[data-goline]');
    if (lb) return select(+lb.dataset.goline, true);
    const mk = e.target.closest('.mark');
    if (mk) return toggle(+mk.dataset.i);
    const head = e.target.closest('.seghead');
    if (head) return activate(+head.parentElement.dataset.i);
    const ln = e.target.closest('.ln');
    if (ln && !String(getSelection())) select(+ln.dataset.n);
  });
  panel.addEventListener('click', e => { const lb = e.target.closest('[data-goline]'); if (lb) { const n = +lb.dataset.goline; select(n); const r = document.getElementById('L' + n).getBoundingClientRect(); if (r.top < headerH() || r.bottom > innerHeight) jumpTo(document.getElementById('L' + n), Math.round(innerHeight * 0.22)); } });
  $('#jBtn').onclick = () => step(1);
  $('#kBtn').onclick = () => step(-1);
  $('#sideMark').onclick = () => toggle(active);
  $('#fileDone').onclick = () => {
    if (S.done[path]) { delete S.done[path]; understood.clear(); } else { S.done[path] = 1; segs.forEach((_, i) => understood.add(i)); }
    S.segs[path] = [...understood]; save(); paintMarks();
  };
  // quiz
  const answers = S.quiz[path] ||= {};
  const paintQ = fs => {
    const i = +fs.dataset.q, x = N.quiz[i], a = answers[i];
    if (a === undefined) return;
    $$('.opt', fs).forEach((b, k) => { b.classList.toggle('right', k === x.answer && a !== undefined); b.classList.toggle('wrong', k === a && a !== x.answer); b.setAttribute('aria-pressed', k === a); });
    $('.answer', fs).innerHTML = `<div class="callout ${a === x.answer ? 'key' : 'warn'}"><p><b>${a === x.answer ? 'Correct.' : 'Not quite.'}</b></p>${md(x.why)}</div>`;
  };
  $$('.quizq').forEach(fs => { paintQ(fs); fs.addEventListener('click', e => { const b = e.target.closest('.opt'); if (b) { answers[+fs.dataset.q] = +b.dataset.k; save(); paintQ(fs); } }); });
  $('#copyTry')?.addEventListener('click', e => copy(commandOf(N.try), e.target));

  activate(0);
  S.last = location.hash; save();
  addEventListener('scroll', onScroll, { passive: true });
  const L = +q.get('L');
  if (L) requestAnimationFrame(() => select(Math.min(L, code.length), true));
  return {
    kind: 'read', path,
    line: n => select(n, true),
    keys: e => {
      if (e.key === 'j') step(1);
      else if (e.key === 'k') step(-1);
      else if (e.key === 'm') toggle(active);
      else if (e.key === 'n' && next) location.hash = href(next.path);
      else if (e.key === 'p' && prev) location.hash = href(prev.path);
    },
    leave: () => removeEventListener('scroll', onScroll),
  };
}
// The exercise may hold a fenced block or a `command`; that is what gets copied.
function commandOf(t) {
  const fence = /```\w*\n([\s\S]*?)\n?```/.exec(t);
  if (fence) return fence[1];
  const codes = [...t.matchAll(/`([^`\n]+)`/g)].map(m => m[1]);
  const cmd = codes.filter(c => /^(\w+=\S+ )*(go|git|node|gofmt|grep|sed|cat|ls|cd)\b/.test(c));
  if (cmd.length) return cmd.join('\n');
  const own = t.split('\n').filter(l => /^\s*(\$ )?(\w+=\S+ )*(go|git|node|gofmt) /.test(l)).map(l => l.trim().replace(/^\$ /, ''));
  return own.length ? own.join('\n') : t;
}
function tryHTML(t) {
  return t.split(/(```\w*\n[\s\S]*?\n?```)/).map(p => p.startsWith('```') ? `<pre class="code">${esc(commandOf(p))}</pre>` : md(p.trim() || '')).join('');
}
function copy(text, btn) {
  const ok = () => { btn.textContent = 'Copied'; setTimeout(() => { btn.textContent = 'Copy command'; }, 1600); };
  const fallback = () => { const a = document.createElement('textarea'); a.value = text; document.body.append(a); a.select(); try { document.execCommand('copy'); ok(); } catch (e) { btn.textContent = 'Select and copy by hand'; } a.remove(); };
  if (navigator.clipboard) navigator.clipboard.writeText(text).then(ok, fallback); else fallback();
}

/* ---------- glossary ---------- */
function renderGlossary(q) {
  const list = [...D.glossary].sort((a, b) => a.term.localeCompare(b.term));
  main.innerHTML = `<div class="page"><h1>Glossary</h1><p class="lede">${list.length} words you will meet on the way, in plain language.</p>
    <label class="field" style="max-width:420px">Filter<input type="search" id="gf" autocomplete="off"></label>
    <div class="glist">${list.map(t => `<section class="gitem" id="g-${t.id}"><h3>${esc(t.term)}</h3>${md(t.def)}</section>`).join('')}</div></div>`;
  $('#gf').oninput = e => { const v = e.target.value.toLowerCase(); $$('.gitem').forEach(el => { el.hidden = !el.textContent.toLowerCase().includes(v); }); };
  const hit = q.get('t') && document.getElementById('g-' + q.get('t'));
  if (hit) { hit.classList.add('hit'); requestAnimationFrame(() => hit.scrollIntoView({ block: 'center' })); }
  return { kind: 'glossary' };
}

/* ---------- search ---------- */
let INDEX = null;
function buildIndex() {
  const ix = [];
  const add = (kind, title, text, url, line, weight) => ix.push({ kind, title, text, url, line, weight, t: title.toLowerCase(), h: (title + ' ' + text).toLowerCase() });
  for (const f of FILES) {
    add('Station', f.path, f.notes ? f.notes.title + '. ' + f.notes.summary : '', href(f.path), f.line, 40);
    if (/\.(go|tmpl|go\.txt)$/.test(f.path)) {
      let block = '';
      f.src.split(/\r?\n/).forEach((l, i) => {
        let m = /^func\s+(?:\(\s*\w*\s*\*?(\w+)[^)]*\)\s*)?(\w+)/.exec(l), name = m && (m[1] ? m[1] + '.' + m[2] : m[2]), what = 'func';
        if (!m && (m = /^(type|var|const)\s+(\w+)/.exec(l))) { name = m[2]; what = m[1]; }
        if (!m && /^(var|const|type) \($/.test(l)) block = l.split(' ')[0];
        else if (block && l === ')') block = '';
        else if (!m && block && (m = /^\t([A-Za-z_]\w*)(?=\s|$|,)/.exec(l))) { name = m[1]; what = block; }
        if (m && name && name !== '_') add('Declaration', name, `${what} in ${f.path}, line ${i + 1}`, `${href(f.path)}?L=${i + 1}`, f.line, 30);
      });
    }
    for (const s of f.notes?.segments || []) add('Note', s.title, `${[s.note, s.why, s.watch, s.go, ...Object.values(s.lines || {})].filter(Boolean).join(' ')} (${f.path})`, `${href(f.path)}?L=${s.from}`, f.line, 10);
  }
  for (const c of CH) add('Chapter', c.title, document.getElementById('ch-' + c.id)?.textContent.replace(/\s+/g, ' ') || '', '#/learn/' + c.id, c.line, 35);
  for (const t of D.glossary) add('Term', t.term, t.def + ' ' + (t.aliases || []).join(' '), '#/glossary?t=' + t.id, '', 25);
  return ix;
}
function search(query) {
  INDEX ||= buildIndex();
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  return INDEX.filter(e => words.every(w => e.h.includes(w)))
    .map(e => [e.weight + words.reduce((a, w) => a + (e.t === w ? 100 : e.t.startsWith(w) ? 40 : e.t.includes(w) ? 25 : 0), 0), e])
    .sort((a, b) => b[0] - a[0]).slice(0, 40).map(x => x[1]);
}
function snippet(text, words) {
  const low = text.toLowerCase(), at = Math.max(0, Math.min(...words.map(w => low.indexOf(w)).filter(i => i >= 0), text.length) - 50);
  let s = esc((at ? '...' : '') + text.slice(at, at + 170).replace(/[`*]/g, '') + (text.length > at + 170 ? '...' : ''));
  const re = new RegExp('(' + words.map(w => esc(w).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|') + ')', 'gi');
  return s.replace(/(&\w+;|&#\d+;)|([^&]+)/g, (m, ent, txt) => ent || txt.replace(re, '<mark>$1</mark>'));
}
let lastQuery = '';
function renderSearch(q) {
  main.innerHTML = `<div class="narrow"><h1>Search the network</h1><input id="q" class="bigsearch" type="search" placeholder="A file, a function, a word..." aria-label="Search files, declarations, notes, chapters and glossary" autocomplete="off" spellcheck="false">
    <p class="muted" id="count" aria-live="polite">Files, declarations, notes, chapters and glossary. Arrows to choose, Enter to open.</p><ol class="results" id="res"></ol></div>`;
  const input = $('#q'), res = $('#res');
  let sel = 0;
  const paint = () => $$('a', res).forEach((a, i) => a.classList.toggle('sel', i === sel));
  const run = () => {
    lastQuery = input.value;
    const hits = search(input.value), words = input.value.toLowerCase().split(/\s+/).filter(Boolean);
    sel = 0;
    res.innerHTML = hits.map(h => `<li><a href="${h.url}" data-line="${h.line}"><b><span class="tag">${h.kind}</span> ${esc(h.title)}</b><span>${snippet(h.text, words)}</span></a></li>`).join('');
    if (words.length) $('#count').textContent = hits.length ? `${hits.length}${hits.length === 40 ? '+' : ''} results` : 'Nothing found. Try a shorter word.';
    paint();
  };
  input.oninput = run;
  input.onkeydown = e => {
    const n = $$('a', res).length;
    if (e.key === 'ArrowDown' && n) { sel = (sel + 1) % n; paint(); $$('a', res)[sel].scrollIntoView({ block: 'nearest' }); e.preventDefault(); }
    if (e.key === 'ArrowUp' && n) { sel = (sel - 1 + n) % n; paint(); $$('a', res)[sel].scrollIntoView({ block: 'nearest' }); e.preventDefault(); }
    if (e.key === 'Enter' && n) $$('a', res)[sel].click();
  };
  input.value = q.get('q') || lastQuery;
  run();
  input.focus(); input.select();
  return { kind: 'search' };
}

/* ---------- router ---------- */
function render() {
  let hash = location.hash || '#/';
  if (!hash.startsWith('#/')) return; // in-page anchor, not a route
  const [p, query = ''] = hash.slice(2).split('?'), q = new URLSearchParams(query);
  const parts = p.split('/').map(x => { try { return decodeURIComponent(x); } catch (e) { return x; } });
  const kind = parts[0] || 'home';
  if (kind === 'read' && view?.kind === 'read' && view.path === parts.slice(1).join('/') && q.get('L')) return view.line(+q.get('L'));
  view?.leave?.();
  closePop(); tip.hidden = true;
  if (kind === 'learn') view = renderLearn(parts[1]);
  else if (kind === 'read') {
    const resume = /^#\/read\/([^?]+)/.exec(S.last)?.[1];
    view = renderRead(parts.slice(1).join('/') || (resume && F.has(decodeURIComponent(resume)) ? decodeURIComponent(resume) : FILES[0].path), q);
  }
  else if (kind === 'glossary') view = renderGlossary(q);
  else if (kind === 'search') view = renderSearch(q);
  else view = renderHome();
  if (view.kind === 'learn') { S.last = hash; save(); }
  $$('.top nav a').forEach(a => a.dataset.nav === (view.kind || kind) ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current'));
  const title = kind === 'read' ? view.path : kind === 'home' ? '' : kind;
  document.title = (title ? title + ' · ' : '') + 'go-eta, station by station';
}
let first = true;
function route() {
  if (!location.hash.startsWith('#/') && location.hash) return;
  if (!first) { scrollTo({ top: 0, behavior: 'instant' }); }
  render();
  if (!first && view?.kind !== 'search') main.focus({ preventScroll: true });
  first = false;
}
addEventListener('hashchange', route);
route();
})();
