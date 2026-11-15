// Capital Jaal UI: choose a participant, then work as them, or open Demo
// mode from the sign-in page. Every view is read from that participant's own
// organisation's database.
import { h, clear, api, store } from './lib.js';
import { pages } from './pages.js';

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
function view(name) { document.body.dataset.view = name; }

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

// demoButton is the one way into Demo mode. With no workspace yet it starts
// one first; the #/demo address carries the choice through seeding.
function demoButton() {
  const btn = h('button', { class: 'gate-btn line' }, 'Demo mode');
  const msg = h('div', { class: 'small' }, 'Four scripted scenarios, run as real transactions. No participant needed.');
  btn.addEventListener('click', async () => {
    btn.disabled = true;
    try {
      const s = await api('/api/session');
      if (s.status !== 'READY' && s.status !== 'SEEDING') await api('/api/session', { method: 'POST' });
      if (isDemo()) await gate(); else location.hash = '#/demo';
    } catch (e) { btn.disabled = false; msg.textContent = e.message; }
  });
  return h('div', { class: 'gate-demo' }, btn, msg);
}

function head(text, side) {
  return h('div', { class: 'gate-head' },
    h('div', {},
      h('h1', {}, 'Capital Jaal'),
      h('p', {}, text),
      h('div', { class: 'gate-rule' }, 'Everything claimed against an invoice can never exceed the invoice.')),
    side);
}

function start(s) {
  view('gate');
  const btn = h('button', { class: 'gate-btn' }, 'Start a workspace');
  btn.addEventListener('click', async () => {
    btn.disabled = true; btn.textContent = 'Starting…';
    try { await api('/api/session', { method: 'POST' }); await gate(); }
    catch (e) { btn.disabled = false; btn.textContent = 'Start a workspace'; msg.textContent = e.message; }
  });
  const msg = h('p', { class: 'small' }, s.error ? 'The last workspace could not be built: ' + s.error : '');
  clear(root, h('div', { class: 'gate' },
    head('A shared network for the claims banks make on an MSME\'s invoices: financing, pledges, guarantees and FX hedges. Four organisations run it on Drunix; each keeps its own copy and its own say.', demoButton()),
    h('div', { class: 'gate-foot' }, btn,
      h('span', { class: 'small' }, 'Your own sandbox on the live network, seeded with fictional participants and invoices. It takes about half a minute.'), msg)));
}

function seeding(s) {
  view('gate');
  const bar = h('div');
  const list = h('ol');
  clear(root, h('div', { class: 'gate' }, head('Building your workspace on the network. Each step is a real transaction, endorsed by three of the four organisations.'),
    h('div', { class: 'seed' }, h('h2', {}, 'Seeding'), h('div', { class: 'meter' }, bar), list)));
  const tick = async () => {
    const cur = await api('/api/session');
    const p = cur.progress || { done: 0, total: 1, steps: [] };
    bar.style.width = Math.min(100, 100 * p.done / p.total) + '%';
    clear(list, (p.steps || []).map(x => h('li', {}, x)));
    if (cur.status === 'SEEDING') app.timer = setTimeout(tick, 1200);
    else gate();
  };
  tick();
}

function choose() {
  view('gate');
  const cols = orgOrder.map(msp => h('div', { class: 'gate-col' },
    h('h2', {}, app.cast.orgs.find(o => o.msp === msp).name),
    h('div', { class: 'small pad' }, orgBlurb[msp]),
    app.cast.members.filter(m => m.msp === msp).map(m =>
      h('button', { class: 'who', onclick: () => { location.hash = '#/overview'; enter(m.id); } },
        h('b', {}, m.short), h('span', {}, m.blurb), h('i', {}, roleOf(m))))));
  const reset = h('button', { class: 'gate-btn line' }, 'Start a fresh workspace');
  reset.addEventListener('click', async () => { reset.disabled = true; await api('/api/session', { method: 'POST' }); gate(); });
  clear(root, h('div', { class: 'gate' },
    head('Choose who you are. You will sign every transaction with that participant\'s own organisation\'s identity, and see only what it needs to know.', demoButton()),
    h('div', { class: 'gate-grid' }, cols),
    h('div', { class: 'gate-foot' }, reset, h('span', { class: 'small' }, 'Workspace ' + app.ws))));
}

const nav = [
  ['overview', 'Overview'], ['invoices', 'Invoices'], ['capacity', 'Capacity estimate'],
  ['audit', 'Audit'], ['network', 'Network'],
];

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

function route() {
  stopTimer();
  if (isDemo() || !app.me) return gate();
  view('console');
  const page = (location.hash.match(/^#\/(\w+)/) || [])[1] || 'overview';
  const work = h('section', { class: 'work' + (page === 'network' ? ' dark' : '') });
  const links = nav.map(([k, label]) => h('a', { href: '#/' + k, 'aria-current': k === page ? 'page' : undefined }, label));
  clear(root, h('div', { class: 'shell' },
    h('header', { class: 'top' },
      h('a', { class: 'brand', href: '#/overview' }, 'Capital Jaal'),
      h('span', { class: 'where' }, 'Workspace ' + app.ws),
      h('div', { class: 'me' },
        h('span', {}, h('b', {}, app.me.short), `${roleOf(app.me)}, ${app.me.org}`),
        h('button', { onclick: signOut }, 'Switch participant'))),
    h('aside', { class: 'rail' }, h('nav', { 'aria-label': 'Console' }, links)),
    work));
  const fn = pages[page] || pages.overview;
  fn(work).catch(err => handle(err, work));
}

// demoMode is opened from the sign-in page only. It runs as the network,
// not as a participant, so it has no navigation of its own.
function demoMode() {
  app.me = null;
  view('console');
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
