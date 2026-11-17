// Capital Jaal UI: choose a participant, then work as them, or open Demo
// mode from the sign-in page. Every view is read from that participant's own
// organisation's database.
import { h, clear, api, store } from './lib.js';
import { pages, workItems } from './pages.js';

const root = document.getElementById('root');
export const app = { cast: null, members: {}, me: null, ws: null, timer: null };

const orgOrder = ['TradeMSP', 'BankAMSP', 'BankBMSP', 'NetworkMSP'];
const orgBlurb = {
  TradeMSP: 'Suppliers and buyers',
  BankAMSP: 'Lender and authorised dealer',
  BankBMSP: 'Lender and factor',
  NetworkMSP: 'Operations, guarantees, reference rates',
};

async function boot() {
  app.cast = await api('/api/cast');
  for (const m of app.cast.members) app.members[m.id] = m;
  await gate();
}

const isDemo = () => /^#\/demo\b/.test(location.hash);
const roleOf = m => m.role.toLowerCase().replace('_', ' ');

const RULE = 'Everything claimed against an invoice can never exceed the invoice.';

// gate is the sign-in: start (or resume) a workspace, then choose who you
// are, or open Demo mode, which needs a workspace but no participant.
async function gate() {
  stopTimer();
  const s = await api('/api/session');
  if (s.status === 'SEEDING') return seeding(s);
  if (s.status !== 'READY') return start(s);
  app.ws = s.ws;
  if (isDemo()) return demoMode();
  const saved = store('jaal.me');
  if (saved && app.members[saved] && location.hash.length > 2) return enter(saved);
  return choose();
}

// frame is the sign-in pages' shell: the console's top bar, no navigation.
function frame(...kids) {
  clear(root, h('div', { class: 'shell solo' },
    h('header', { class: 'top' },
      h('span', { class: 'brand' }, 'Capital Jaal'),
      h('span', { class: 'where' }, app.ws ? 'Workspace ' + app.ws : 'Not signed in')),
    h('section', { class: 'work' }, h('div', { class: 'signin' }, kids))));
}

// demoPanel is the one way into Demo mode. With no workspace yet it starts
// one first; the #/demo address carries the choice through seeding.
function demoPanel() {
  const btn = h('button', { class: 'btn ghost' }, 'Open Demo mode');
  const msg = h('p', { class: 'small muted' });
  btn.addEventListener('click', async () => {
    btn.disabled = true;
    try {
      const s = await api('/api/session');
      if (s.status !== 'READY' && s.status !== 'SEEDING') await api('/api/session', { method: 'POST' });
      if (isDemo()) await gate(); else location.hash = '#/demo';
    } catch (e) { btn.disabled = false; msg.textContent = e.message; }
  });
  return h('div', { class: 'panel' },
    h('h2', {}, 'Demo mode'),
    h('p', {}, 'Four scripted scenarios, run as real transactions on the network. No participant needed.'),
    h('p', {}, btn), msg);
}

function start(s) {
  app.ws = null;
  const btn = h('button', { class: 'btn' }, 'Start a workspace');
  const msg = h('p', { class: 'small' }, s.error ? 'The last workspace could not be built: ' + s.error : '');
  btn.addEventListener('click', async () => {
    btn.disabled = true; btn.textContent = 'Starting…';
    try { await api('/api/session', { method: 'POST' }); await gate(); }
    catch (e) { btn.disabled = false; btn.textContent = 'Start a workspace'; msg.textContent = e.message; }
  });
  frame(
    h('h1', {}, 'Capital Jaal'),
    h('p', { class: 'lede' }, 'A shared network for the claims banks make on an MSME\'s invoices: financing, hypothecation, guarantee cover and FX hedges. Four organisations run it on Drunix; each keeps its own copy and its own say.'),
    h('p', { class: 'rule-line' }, RULE),
    h('div', { class: 'grid2' },
      h('div', { class: 'panel' },
        h('h2', {}, 'Your workspace'),
        h('p', {}, 'Your own sandbox on the live network, seeded with fictional participants and invoices. It takes about half a minute.'),
        h('p', {}, btn), msg),
      demoPanel()));
}

function seeding(s) {
  app.ws = s.ws || app.ws;
  const bar = h('div');
  const list = h('ol', { class: 'seedlist' });
  const count = h('span', { class: 'small muted' });
  frame(
    h('h1', {}, 'Building your workspace'),
    h('p', { class: 'lede' }, 'Each step is a real transaction, endorsed by three of the four organisations.'),
    h('div', { class: 'panel' }, count, h('div', { class: 'meter' }, bar), list));
  const tick = async () => {
    const cur = await api('/api/session');
    const p = cur.progress || { done: 0, total: 1, steps: [] };
    bar.style.width = Math.min(100, 100 * p.done / p.total) + '%';
    count.textContent = `${p.done} of ${p.total} steps`;
    clear(list, (p.steps || []).map(x => h('li', {}, x)));
    if (cur.status === 'SEEDING') app.timer = setTimeout(tick, 1200);
    else gate();
  };
  tick();
}

function choose() {
  const signIn = id => { location.hash = '#/overview'; enter(id); };
  const rows = orgOrder.flatMap(msp => [
    h('tr', { class: 'group' }, h('th', { colspan: 3 },
      app.cast.orgs.find(o => o.msp === msp).name, h('span', {}, orgBlurb[msp]))),
    ...app.cast.members.filter(m => m.msp === msp).map(m =>
      h('tr', { class: 'pick', onclick: () => signIn(m.id) },
        h('td', {}, h('span', { class: 'who' }, m.short), h('span', { class: 'small muted' }, m.blurb)),
        h('td', { class: 'nw' }, roleOf(m)),
        h('td', { class: 'nw' }, h('button', { class: 'btn ghost', 'aria-label': `Sign in as ${m.short}`, onclick: e => { e.stopPropagation(); signIn(m.id); } }, 'Sign in')))),
  ]);
  const reset = h('button', { class: 'btn ghost' }, 'Start a fresh workspace');
  reset.addEventListener('click', async () => { reset.disabled = true; await api('/api/session', { method: 'POST' }); gate(); });
  frame(
    h('h1', {}, 'Sign in'),
    h('p', { class: 'lede' }, 'Choose who you are. You sign every transaction with that participant\'s own organisation\'s identity, and see only what it needs to know.'),
    h('div', { class: 'grid2' },
      h('table', {},
        h('thead', {}, h('tr', {}, h('th', {}, 'Participant'), h('th', {}, 'Role'), h('th', {}))),
        h('tbody', {}, rows)),
      h('div', { class: 'side' },
        demoPanel(),
        h('div', { class: 'panel' },
          h('h2', {}, 'Workspace'),
          h('p', {}, 'Every participant here is fictional, and this workspace is yours alone. A fresh one starts again from the seeded invoices.'),
          h('p', {}, reset)))));
}

// Each role sees only the pages it can use, named for what it does there.
// The page title always repeats the menu label, so the two never disagree.
const invoicesLabel = { SUPPLIER: 'My invoices', BUYER: 'Invoices to pay', LENDER: 'Invoices you can finance' };
const capacityLabel = { SUPPLIER: 'My capacity estimate', LENDER: 'Capacity estimates' };

function navFor(m) {
  const work = [['overview', 'Home'], ['invoices', invoicesLabel[m.role] || 'Invoices']];
  if (capacityLabel[m.role]) work.push(['capacity', capacityLabel[m.role]]);
  return [['Your work', work], ['The network', [['audit', 'Audit trail'], ['network', 'Nodes and health']]]];
}

export function navLabel(page) {
  for (const [, items] of navFor(app.me)) for (const [k, label] of items) if (k === page) return label;
  return page;
}

function enter(id) {
  app.me = app.members[id];
  store('jaal.me', id);
  route();
}

// signOut returns to the sign-in page from the console or from Demo mode.
function signOut() {
  app.me = null; store('jaal.me', null);
  history.replaceState(null, '', location.pathname);
  gate().catch(fatal);
}

// switcher changes participant without leaving the page, so the same
// invoice can be seen as BankA, then as BankB, then as the supplier.
function switcher() {
  const sel = h('select', { 'aria-label': 'Signed in as' },
    orgOrder.map(msp => h('optgroup', { label: app.cast.orgs.find(o => o.msp === msp).name },
      app.cast.members.filter(m => m.msp === msp).map(m =>
        h('option', { value: m.id, selected: m.id === app.me.id }, `${m.short}, ${roleOf(m)}`)))));
  sel.addEventListener('change', () => enter(sel.value));
  return sel;
}

function route() {
  stopTimer();
  if (isDemo() || !app.me) return gate();
  const groups = navFor(app.me);
  const allowed = groups.flatMap(([, items]) => items.map(([k]) => k));
  let page = (location.hash.match(/^#\/(\w+)/) || [])[1] || 'overview';
  if (!allowed.includes(page)) { page = 'overview'; history.replaceState(null, '', '#/overview'); }
  const work = h('section', { class: 'work' });
  let home;
  const rail = h('nav', { 'aria-label': 'Console' },
    groups.map(([title, items]) => h('div', { class: 'rail-group' },
      h('div', { class: 'rail-h' }, title),
      items.map(([k, label]) => {
        const a = h('a', { href: '#/' + k, 'aria-current': k === page ? 'page' : undefined }, h('span', {}, label));
        if (k === 'overview') home = a;
        return a;
      }))),
    h('div', { class: 'rail-group' }, h('div', { class: 'rail-h' }, 'Walkthrough'), h('a', { href: '#/demo' }, h('span', {}, 'Demo mode'))));
  clear(root, h('div', { class: 'shell' },
    h('header', { class: 'top' },
      h('a', { class: 'brand', href: '#/overview' }, 'Capital Jaal'),
      h('span', { class: 'where' }, 'Workspace ' + app.ws),
      h('div', { class: 'me' },
        h('label', { class: 'switch' }, h('span', {}, 'Signed in as'), switcher()),
        h('span', { class: 'org' }, `${app.me.org} organisation`),
        h('button', { onclick: signOut }, 'Sign out'))),
    h('aside', { class: 'rail' }, rail),
    work));
  const fn = pages[page] || pages.overview;
  fn(work).catch(err => handle(err, work));
  // How much is waiting for this participant, on the Home link.
  api(`/api/snapshot?as=${encodeURIComponent(app.me.id)}`).then(s => {
    const n = workItems(s).length;
    if (n && home) home.append(h('span', { class: 'count', title: `${n} waiting for you` }, String(n)));
  }).catch(() => { /* the count is a convenience */ });
}

// demoMode is opened from the sign-in page only. It runs as the network,
// not as a participant, so it has no navigation of its own.
function demoMode() {
  app.me = null;
  const work = h('section', { class: 'work' });
  clear(root, h('div', { class: 'shell solo' },
    h('header', { class: 'top' },
      h('span', { class: 'brand' }, 'Capital Jaal'),
      h('span', { class: 'where' }, 'Workspace ' + app.ws),
      h('div', { class: 'me' }, h('button', { onclick: signOut }, 'Back to sign-in'))),
    work));
  pages.demo(work).catch(err => handle(err, work));
}

function handle(err, work) {
  if (err.code === 'NO_WORKSPACE' || err.code === 'WORKSPACE_NOT_READY') { app.me = null; return gate(); }
  clear(work, h('h1', {}, 'Something went wrong'), h('p', {}, err.message), h('p', { class: 'small muted' }, 'If a node was just stopped, wait a few seconds and reload.'));
}

export function every(ms, fn) {
  stopTimer();
  const loop = async () => { try { await fn(); } catch { /* keep polling */ } app.timer = setTimeout(loop, ms); };
  app.timer = setTimeout(loop, ms);
}
function stopTimer() { if (app.timer) clearTimeout(app.timer); app.timer = null; }

export function rerender() { route(); }

function fatal(err) { clear(root, h('p', { class: 'pad' }, 'Could not reach the API: ' + err.message)); }

window.addEventListener('hashchange', () => { if (isDemo()) gate().catch(fatal); else if (app.me) route(); });
boot().catch(fatal);
