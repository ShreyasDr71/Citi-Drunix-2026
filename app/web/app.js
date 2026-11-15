// Capital Jaal UI: choose a participant, then work as them. Every view is
// read from that participant's own organisation's database.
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

// gate is the sign-in: start (or resume) a workspace, then choose who you are.
async function gate() {
  stopTimer();
  const s = await api('/api/session');
  if (s.status === 'SEEDING') return seeding(s);
  if (s.status !== 'READY') return start(s);
  app.ws = s.ws;
  const saved = store('jaal.me');
  if (saved && app.members[saved] && location.hash.length > 2) return enter(saved);
  return choose();
}

function head(text) {
  return h('div', { class: 'gate-head' },
    h('h1', {}, 'Capital Jaal'),
    h('p', {}, text),
    h('div', { class: 'gate-rule' }, 'Everything claimed against an invoice can never exceed the invoice.'));
}

function start(s) {
  const btn = h('button', { class: 'btn black' }, 'Start a workspace');
  btn.addEventListener('click', async () => {
    btn.disabled = true; btn.textContent = 'Starting…';
    try { await api('/api/session', { method: 'POST' }); await gate(); }
    catch (e) { btn.disabled = false; btn.textContent = 'Start a workspace'; msg.textContent = e.message; }
  });
  const msg = h('p', { class: 'small' }, s.error ? 'The last workspace could not be built: ' + s.error : '');
  clear(root, h('div', { class: 'gate' },
    head('A shared network for the claims banks make on an MSME\'s invoices: financing, pledges, guarantees and FX hedges. Four organisations run it on Drunix; each keeps its own copy and its own say.'),
    h('div', { class: 'gate-foot' }, btn,
      h('span', { class: 'small' }, 'Your own sandbox on the live network, seeded with fictional participants and invoices. It takes about half a minute.'), msg)));
}

function seeding(s) {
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
  const cols = orgOrder.map(msp => h('div', { class: 'gate-col' },
    h('h2', {}, app.cast.orgs.find(o => o.msp === msp).name),
    h('div', { class: 'small pad' }, orgBlurb[msp]),
    app.cast.members.filter(m => m.msp === msp).map(m =>
      h('button', { class: 'who', onclick: () => { location.hash = '#/overview'; enter(m.id); } },
        h('b', {}, m.short), h('span', {}, m.blurb), h('i', {}, m.role.toLowerCase().replace('_', ' '))))));
  const reset = h('button', { class: 'btn ghost' }, 'Start a fresh workspace');
  reset.addEventListener('click', async () => { reset.disabled = true; await api('/api/session', { method: 'POST' }); gate(); });
  clear(root, h('div', { class: 'gate' },
    head('Choose who you are. You will sign every transaction with that participant\'s own organisation\'s identity, and see only what it needs to know.'),
    h('div', { class: 'gate-grid' }, cols),
    h('div', { class: 'gate-foot' }, reset, h('span', { class: 'small' }, 'Workspace ' + app.ws))));
}

const nav = [
  ['overview', 'Overview'], ['invoices', 'Invoices'], ['capacity', 'Capacity estimate'],
  ['demo', 'Demo mode'], ['audit', 'Audit'], ['network', 'Network'],
];

function enter(id) {
  app.me = app.members[id];
  store('jaal.me', id);
  route();
}

function route() {
  stopTimer();
  if (!app.me) return gate();
  const page = (location.hash.match(/^#\/(\w+)/) || [])[1] || 'overview';
  const work = h('section', { class: 'work' });
  const links = nav.map(([k, label]) => h('a', { href: '#/' + k, 'aria-current': k === page ? 'page' : undefined }, label));
  const sw = h('button', {}, 'Switch participant');
  sw.addEventListener('click', () => { app.me = null; store('jaal.me', null); history.replaceState(null, '', location.pathname); choose(); });
  clear(root, h('div', { class: 'shell' },
    h('aside', { class: 'rail' }, h('div', { class: 'brand' }, 'Capital Jaal'), h('nav', {}, links),
      h('div', { class: 'me' }, 'Signed in as', h('b', {}, app.me.short), `${app.me.role.toLowerCase().replace('_', ' ')}, ${app.me.org}`, h('br'), sw)),
    work));
  const fn = pages[page] || pages.overview;
  fn(work).catch(err => handle(err, work));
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

window.addEventListener('hashchange', () => { if (app.me) route(); });
boot().catch(err => clear(root, h('p', { class: 'pad' }, 'Could not reach the API: ' + err.message)));
