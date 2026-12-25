// node docs/onboarding/shell/browser-check.mjs [page.html]
// Chrome: set CHROME, or have one on PATH. Screenshots go to SHOTS, by default a temporary folder.
// Where Chrome's system libraries are not installed (libnspr4, libnss3, libasound): LD_LIBRARY_PATH=<dir> node ...  (Node 24, headless Chrome over CDP, no packages)
import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync, mkdirSync, rmSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname, resolve, delimiter } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const PAGE = pathToFileURL(resolve(process.argv[2] || join(HERE, '../go-eta-guide.html'))).href;
const SHOTS = process.env.SHOTS ? resolve(process.env.SHOTS) : join(tmpdir(), 'go-eta-guide-shots');
const NAMES = ['google-chrome', 'google-chrome-stable', 'chromium', 'chromium-browser', 'chrome', 'chrome.exe'];
const CHROME = process.env.CHROME || (process.env.PATH || '').split(delimiter).flatMap((d) => NAMES.map((n) => join(d, n))).find((p) => existsSync(p));
if (!CHROME) { console.error(`No Chrome found: set CHROME to its path, or put one of ${NAMES.join(', ')} on PATH.`); process.exit(2); }
mkdirSync(SHOTS, { recursive: true });
const profile = mkdtempSync(join(tmpdir(), 'guide-chrome-'));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const chrome = spawn(CHROME, ['--headless=new', '--remote-debugging-port=0', '--user-data-dir=' + profile, '--no-first-run', '--hide-scrollbars', '--disable-background-timer-throttling', '--disable-renderer-backgrounding', '--disable-backgrounding-occluded-windows', 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
let chromeErr = '';
chrome.stderr.on('data', (d) => { chromeErr = (chromeErr + d).slice(-2000); });
let port;
for (let i = 0; i < 100 && !port; i++) { await sleep(100); const f = join(profile, 'DevToolsActivePort'); if (existsSync(f)) port = readFileSync(f, 'utf8').split('\n'); }
if (!port) { console.error('Chrome did not start. If a shared library is missing, set LD_LIBRARY_PATH.\n' + chromeErr); process.exit(2); }
const ws = new WebSocket(`ws://127.0.0.1:${port[0]}${port[1]}`);
await new Promise((r) => (ws.onopen = r));
let id = 0;
const waiting = new Map(), listeners = new Map();
ws.onmessage = (m) => {
  const d = JSON.parse(m.data);
  if (d.id) { const [ok, no] = waiting.get(d.id); waiting.delete(d.id); d.error ? no(new Error(d.error.message)) : ok(d.result); }
  else listeners.get(d.sessionId)?.(d.method, d.params);
};
const send = (method, params = {}, sessionId) => new Promise((ok, no) => { waiting.set(++id, [ok, no]); ws.send(JSON.stringify({ id, method, params, sessionId })); });

const failures = [], results = [];
const check = (name, ok, detail = '') => { results.push(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail ? '  (' + detail + ')' : ''}`); if (!ok) failures.push(name); };

async function tab(label) {
  // one browser context per tab, so parallel parts do not share localStorage
  const { browserContextId } = await send('Target.createBrowserContext');
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId, newWindow: true });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const s = (m, p) => send(m, p, sessionId);
  const t = { errors: [], requests: [], context: browserContextId };
  listeners.set(sessionId, (method, p) => {
    if (method === 'Runtime.exceptionThrown') t.errors.push(p.exceptionDetails.exception?.description || p.exceptionDetails.text);
    if (method === 'Runtime.consoleAPICalled' && ['error', 'warning'].includes(p.type)) t.errors.push(p.args.map((a) => a.value ?? a.description).join(' '));
    if (method === 'Log.entryAdded' && p.entry.level === 'error') t.errors.push(p.entry.text);
    if (method === 'Network.requestWillBeSent' && !/^(file|data|about|blob):/.test(p.request.url)) t.requests.push(p.request.url);
  });
  await s('Page.enable'); await s('Runtime.enable'); await s('Network.enable'); await s('Log.enable'); await s('Emulation.setFocusEmulationEnabled', { enabled: true });
  t.ev = async (expr) => {
    const r = await s('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description + ' in ' + expr);
    return r.result.value;
  };
  t.size = async (w, h = 900, dark = false) => {
    await s('Emulation.setDeviceMetricsOverride', { width: w, height: h, deviceScaleFactor: 1, mobile: w < 500 });
    await s('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: dark ? 'dark' : 'light' }] });
  };
  t.go = async (hash) => {
    if ((await t.ev('location.href')).startsWith(PAGE)) await t.ev(`location.hash=${JSON.stringify(hash)}`);
    else { await s('Page.navigate', { url: PAGE + hash }); await ready(); }
    await t.ev('document.fonts.ready.then(()=>new Promise(r=>setTimeout(r,120)))');
  };
  const ready = async () => { for (let i = 0; i < 200; i++) { await sleep(60); if (await t.ev('!window.__old && document.readyState==="complete" && !!document.querySelector("main>*")').catch(() => false)) return; } throw new Error('page did not load'); };
  t.reload = async () => { await sleep(300); await t.ev('window.__old=1'); await s('Page.reload'); await ready(); await t.ev('document.fonts.ready.then(()=>1)'); };
  t.key = async (key, code = key, mod = 0) => {
    const windowsVirtualKeyCode = { Escape: 27, Enter: 13 }[key];
    await s('Input.dispatchKeyEvent', { type: 'keyDown', key, code, windowsVirtualKeyCode, modifiers: mod, text: key === 'Enter' ? '\r' : key.length === 1 && !mod ? key : undefined });
    await s('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode, modifiers: mod });
    await sleep(120);
  };
  t.click = async (sel) => {
    const p = await t.ev(`(()=>{const e=document.querySelector(${JSON.stringify(sel)});if(!e)return null;e.scrollIntoView({block:'center',behavior:'instant'});const c=e.querySelector?.('.dot')||e;const r=c.getBoundingClientRect();return[r.x+r.width/2,r.y+r.height/2]})()`);
    if (!p) throw new Error('nothing to click: ' + sel);
    await sleep(150);
    for (const type of ['mouseMoved', 'mousePressed', 'mouseReleased']) await s('Input.dispatchMouseEvent', { type, x: p[0], y: p[1], button: 'left', clickCount: 1 });
    await sleep(150);
  };
  t.shot = async (name, full = false, clip) => {
    if (full) { const h = await t.ev('Math.min(document.documentElement.scrollHeight,4000)'), w = await t.ev('innerWidth'); clip = { x: 0, y: 0, width: w, height: h, scale: 1 }; }
    const { data } = await s('Page.captureScreenshot', { format: 'png', clip, captureBeyondViewport: full || !!clip });
    writeFileSync(join(SHOTS, name + '.png'), Buffer.from(data, 'base64'));
  };
  // elements sticking out of the viewport without a scrolling ancestor of their own
  t.overflow = () => t.ev(`(()=>{const vw=document.documentElement.clientWidth,bad=[];for(const e of document.querySelectorAll('main *, .top *')){const r=e.getBoundingClientRect();if(!r.width||r.right<=vw+1)continue;let p=e.parentElement,ok=false;while(p&&p!==document.body){if(/auto|scroll|hidden/.test(getComputedStyle(p).overflowX)){ok=true;break}p=p.parentElement}if(!ok)bad.push(e.tagName+'.'+(e.getAttribute('class')||'')+' '+Math.round(r.right))}if(document.documentElement.scrollWidth>vw+1)bad.push('document '+document.documentElement.scrollWidth);return bad.slice(0,4).join(', ')})()`);
  t.finish = () => { check(`${label}: no console errors`, !t.errors.length, t.errors.slice(0, 3).join(' | ')); check(`${label}: no network requests`, !t.requests.length, t.requests.slice(0, 3).join(' ')); };
  return t;
}

async function part(label, fn) {
  const t = await tab(label), started = Date.now();
  try { await fn(t); } catch (e) { check(label + ': ran to the end', false, e.message.slice(0, 300)); }
  t.finish();
  if (process.env.TIMING) console.log(label, Date.now() - started, 'ms');
}

const viewports = [[1440, 900], [900, 900], [390, 844]];
const pages = [['home', '#/'], ['reader', '#/read/queue/runner.go?L=110'], ['glossary', '#/glossary'], ['search', '#/search?q=claim']];
const jobs = viewports.flatMap(([w, h]) => [false, true].map((dark) => part(`${w}${dark ? '-dark' : '-light'}`, async (t) => {
  const tag = `${w}-${dark ? 'dark' : 'light'}`;
  await t.size(w, h, dark);
  for (const [name, hash] of pages) {
    await t.go(hash);
    await sleep(200);
    const o = await t.overflow();
    check(`${tag} ${name}: no horizontal overflow`, !o, o);
    await t.shot(`${name}-${tag}`);
    if (name === 'home') await t.shot(`home-full-${tag}`, true);
  }
})));

jobs.push(part('chapters', async (t) => {
  await t.size(1440);
  await t.go('#/learn');
  const ids = await t.ev(`[...document.querySelectorAll('.toc a')].map(a=>a.getAttribute('href').slice(8))`);
  check('chapters listed', ids.length > 0, ids.length + ' chapters');
  for (const [i, cid] of ids.entries()) {
    for (const w of [1440, 390]) {
      await t.size(w, w < 500 ? 844 : 900, w < 500);
      await t.go('#/learn/' + cid);
      const o = await t.overflow();
      check(`chapter ${cid} at ${w}: shown, no overflow`, !o && await t.ev(`!!document.querySelector('#chapterSlot #ch-${cid}')`), o);
      if (i < 2 || w === 390) await t.shot(`chapter-${cid}-${w}`);
    }
  }
  await t.size(1440);
  await t.go('#/learn/' + ids.at(-1));
  await t.click('#chNext');
  check('after the last chapter comes station 1', await t.ev('location.hash') === '#/read/go.mod');
  if (ids.length > 1) { await t.go('#/learn/' + ids[0]); await t.click('#chNext'); check('next chapter button', await t.ev('location.hash') === '#/learn/' + ids[1]); check('previous chapter is stored again, marked read', await t.ev(`!!document.querySelector('#chapterStore #ch-${ids[0]}') && !!document.querySelector('.toc a.visited')`)); }
}));

jobs.push(part('reader', async (t) => {
  await t.size(1440);
  await t.go('#/');
  const buttons = () => t.ev(`[...document.querySelectorAll('.hero .btn:not(#reset)')].map(a=>(a.classList.contains('ghost')?'ghost ':'primary ')+a.textContent+' '+a.getAttribute('href')).join(' | ')`);
  const first = await buttons();
  check('first visit: chapter 1 is primary, code is secondary', first === 'primary Start here: chapter 1 #/learn/start | ghost Go straight to the code #/read/go.mod', first);
  check('reading time shown in hours', await t.ev(`/about \\d+ hours to read/.test(document.querySelector('.hero').textContent) && !/\\d+ min\\b/.test(document.querySelector('.hero').textContent)`));
  await t.click('.mapframe a[href="#/read/amount.go"]');
  check('map station click opens the file', await t.ev('location.hash') === '#/read/amount.go');
  check('real line count', await t.ev(`document.querySelectorAll('.ln').length`) === 282);
  const pos = () => t.ev(`document.querySelector('.notenav .pos').textContent`);
  const a = await pos(); await t.key('j'); const b = await pos(); await t.key('j'); const c = await pos(); await t.key('k');
  check('j and k move between segments', a !== b && b !== c && await pos() === b, `${a} / ${b}`);
  await t.ev(`scrollTo({top:2500,behavior:'instant'})`); await sleep(300);
  const d = await pos(); check('scrolling changes the active segment', d !== b, d);
  check('active segment is on screen', await t.ev(`(()=>{const r=document.querySelector('.seg.active').getBoundingClientRect();return r.bottom>60&&r.top<innerHeight})()`));
  await t.ev(`scrollTo({top:document.body.scrollHeight,behavior:'instant'})`); await sleep(300);
  check('last segment reachable by scrolling', await t.ev(`document.querySelector('.seg:last-child').classList.contains('active')`), await pos());
  await t.ev(`scrollTo({top:0,behavior:'instant'})`); await sleep(200);
  await t.click('.ln.has .src');
  check('selecting a line shows its remark', await t.ev(`!!document.querySelector('.notebody .nb.line') && /\\?L=\\d+$/.test(location.hash)`));
  await t.shot('reader-line-selected');
  await t.key('m');
  check('m marks a segment understood', await t.ev(`document.querySelectorAll('.seg.understood').length`) === 1);
  await t.click('#quiz .quizq[data-q="0"] .opt[data-k="0"]');
  check('quiz gives immediate feedback', await t.ev(`!!document.querySelector('.quizq[data-q="0"] .callout') && !!document.querySelector('.quizq[data-q="0"] .opt.right')`));
  await t.ev(`document.querySelector('#quiz').scrollIntoView({behavior:'instant'})`); await t.shot('reader-quiz');
  await send('Browser.grantPermissions', { browserContextId: t.context, permissions: ['clipboardReadWrite', 'clipboardSanitizedWrite'] });
  await t.click('#copyTry');
  const copied = await t.ev(`Promise.all([navigator.clipboard.readText(), document.querySelector('#copyTry').textContent])`);
  check('copy button puts the exercise command on the clipboard', copied[1] === 'Copied' && /\bgo (test|run|doc|build|vet|list)\b/.test(copied[0]), copied.join(' / ').replaceAll('\n', ' ; ').slice(0, 120));
  await t.click('#fileDone');
  await t.reload();
  const kept = await t.ev(`[!!document.querySelector('#fileDone[aria-pressed=true]'), !!document.querySelector('.quizq[data-q="0"] .callout'), document.querySelectorAll('.seg.understood').length].join()`);
  check('progress survives reload', /^true,true,([2-9]|\d\d)/.test(kept), kept);
  await t.go('#/');
  check('home shows progress and continue', await t.ev(`document.querySelector('.bignum').textContent==='1' && !!document.querySelector('.mapframe a.visited.done[href="#/read/amount.go"]') && document.body.textContent.includes('Continue where you left off')`));
  const back = await buttons();
  check('with progress: continue is the primary button', /^primary Continue where you left off #\/read\/amount\.go(\?L=\d+)? \| ghost /.test(back) && back.split('primary').length === 2, back);
  await t.click('#reset'); check('reset asks first', await t.ev(`document.querySelector('#resetDlg').open`));
  await t.click('#resetYes'); check('reset clears progress', await t.ev(`document.querySelector('.bignum').textContent`) === '0');
  await t.go('#/read/queue/runner.go'); const t0 = Date.now(); await t.key('j'); await t.key('n');
  check('n goes to the next station', await t.ev('location.hash') === '#/read/queue/runner_test.go', `${Date.now() - t0} ms`);
  const ms = await t.ev(`new Promise(r=>{const t=performance.now();location.hash='#/read/codes/lists/data/ActivityCodes.json';setTimeout(()=>{document.body.offsetHeight;r(Math.round(performance.now()-t))},0)})`);
  check('largest data file renders quickly', ms < 2500, ms + ' ms');
  const bad = await t.ev(`(()=>{const d=JSON.parse(document.getElementById('guide-data').textContent);return d.files.filter(f=>{const div=document.createElement('div');return window.GuideHighlight(f.path,f.src).some((h,i)=>{div.innerHTML=h;return div.textContent!==f.src.split(/\\r?\\n/)[i]})}).map(f=>f.path).join(' ')})()`);
  check('highlighted text equals the source, every file', !bad, bad);
  const cls = await t.ev(`window.GuideHighlight('a.go',"x := 'a' // c\\ny := \`r\\n// no\` + \\"//s\\" /* b\\n */ func f()")`);
  check('highlighter: comments, raw strings, runes', /tk-s">&#39;a/.test(cls[0]) && /tk-c">\/\/ c/.test(cls[0]) && /tk-s">\/\/ no/.test(cls[2]) && /tk-s">&quot;\/\/s/.test(cls[2]) && /tk-c"> \*\//.test(cls[3]) && /tk-f">f/.test(cls[3]), '');
  await t.go('#/read/amount.go');
  await t.ev(`document.activeElement.blur()`); await t.key('/');
  check('/ opens search', await t.ev(`document.activeElement.id`) === 'q');
  await t.ev(`(()=>{const q=document.querySelector('#q');q.value='RunOnce';q.dispatchEvent(new Event('input'))})()`);
  check('search finds a declaration', await t.ev(`[...document.querySelectorAll('.results a')].some(a=>a.textContent.includes('Runner.RunOnce'))`));
  await t.key('Enter'); await sleep(200);
  check('Enter opens the result at its line', await t.ev('location.hash').then((h) => h.startsWith('#/read/queue/runner.go?L=')) && await t.ev(`!!document.querySelector('.ln.sel')`));
  await t.key('k', 'KeyK', 2); check('Ctrl+K opens search', await t.ev(`location.hash`) === '#/search');
  await t.key('Escape'); check('Escape leaves search', await t.ev(`location.hash.startsWith('#/read/')`));
  await t.ev(`document.activeElement.blur()`); await t.key('?'); check('? shows help', await t.ev(`document.querySelector('#help').open`)); await t.key('Escape'); check('Escape closes help', await t.ev(`!document.querySelector('#help').open`));
  await t.go('#/read/amount.go'); await t.click('.shead .term');
  check('term popover', await t.ev(`!document.querySelector('#pop').hidden`));
  await t.shot('popover'); await t.key('Escape');
  await t.click('#themeBtn'); await t.click('#themeBtn'); check('theme toggle', await t.ev(`document.documentElement.dataset.theme`) === 'dark');
  await t.reload(); check('theme survives reload', await t.ev(`document.documentElement.dataset.theme`) === 'dark');
  await t.size(390, 844); await t.go('#/read/amount.go');
  check('phone: notes follow their code', await t.ev(`getComputedStyle(document.querySelector('.inline-note')).display==='block' && getComputedStyle(document.querySelector('.notecol')).display==='none'`));
  await t.click('.ln.has .src'); check('phone: line remark inline', await t.ev(`!!document.querySelector('.lineinline')`));
  await t.shot('reader-phone-line');
  await t.go('#/'); check('phone: vertical line diagram', await t.ev(`getComputedStyle(document.querySelector('.vmap')).display!=='none' && getComputedStyle(document.querySelector('.mapframe.wide')).display==='none'`));
  await t.size(360, 800); for (const h of ['#/', '#/read/README.md', '#/read/receipt/build.go', '#/glossary']) { await t.go(h); const o = await t.overflow(); check(`360px ${h}: no overflow`, !o, o); }
  await t.size(1440); await t.go('#/'); await t.ev(`document.querySelector('.mapframe a[href="#/read/client.go"]').focus()`); await sleep(100);
  check('station focus shows a label', await t.ev(`!document.querySelector('#tip').hidden && document.querySelector('#tip').textContent.includes('client.go')`));
  await t.shot('home-focus');
}));

jobs.push(part('ligatures', async (t) => {
  // every element and pseudo-element in the mono font, on every chapter and in the reader
  const on = () => t.ev(`(()=>{let n=0;const bad=[];for(const e of document.querySelectorAll('body *'))for(const ps of [null,'::before','::after']){const c=getComputedStyle(e,ps);if(!c.fontFamily.includes('JetBrains'))continue;n++;if(c.fontVariantLigatures!=='none'||!/"liga" 0/.test(c.fontFeatureSettings)||!/"calt" 0/.test(c.fontFeatureSettings))bad.push(e.tagName+'.'+e.getAttribute('class'))}return[n,bad.slice(0,3).join(' ')]})()`);
  // screenshot of the first element holding one of the operators, enlarged three times
  const zoom = async (sel, name) => {
    const r = await t.ev(`(()=>{const all=[...document.querySelectorAll(${JSON.stringify(sel)})];const e=all.find(x=>/!=|:=/.test(x.textContent));if(!e)return null;e.scrollIntoView({block:'center',behavior:'instant'});const r=e.getBoundingClientRect();return{x:r.x+scrollX,y:r.y+scrollY,width:Math.min(r.width,520),height:Math.min(r.height,260),text:e.textContent}})()`);
    check(`${name}: found code with != or :=`, !!r);
    if (r) await t.shot(name, false, { x: r.x, y: r.y, width: r.width, height: r.height, scale: 3 });
  };
  await t.size(1440);
  for (const dark of [false, true]) {
    const tag = dark ? 'dark' : 'light';
    await t.size(1440, 900, dark);
    await t.go('#/learn');
    const ids = await t.ev(`[...document.querySelectorAll('.toc a')].map(a=>a.getAttribute('href').slice(8))`);
    let total = 0; const bad = [];
    for (const cid of ids) { await t.go('#/learn/' + cid); const [n, b] = await on(); total += n; if (b) bad.push(cid + ' ' + b); }
    check(`${tag}: ligatures off in mono text of all chapters`, total > 0 && !bad.length, bad.join(', ') || total + ' boxes');
    await t.go('#/learn/' + ids[10]);
    await zoom('#chapterSlot pre.code', 'zoom-chapter11-' + tag);
    await t.go('#/read/queue/runner.go');
    const [n, b] = await on();
    check(`${tag}: ligatures off in the reader`, n > 0 && !b, b || n + ' boxes');
    await zoom('.codecol .seg', 'zoom-reader-' + tag);
  }
}));

await Promise.all(jobs);
ws.close(); chrome.kill(); await sleep(300); rmSync(profile, { recursive: true, force: true });
console.log(results.join('\n'));
console.log('screenshots: ' + SHOTS);
console.log(failures.length ? `${failures.length} FAILED of ${results.length}` : `all ${results.length} checks passed`);
process.exit(failures.length ? 1 : 0);
