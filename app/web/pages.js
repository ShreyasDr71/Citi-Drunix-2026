// The console's pages. Each reads from the signed-in participant's own
// organisation's database, through the API's need-to-know views.
import { h, clear, api, money, amt, when, today, status, prettify, toMinor } from './lib.js';
import { capBar, legend, actionForm, claimLabel, outcome, takeFlash, aiOn, askAI, aiButton } from './parts.js';
import { app, every, rerender, navLabel, openAs } from './app.js';

const q = p => `${p}${p.includes('?') ? '&' : '?'}as=${encodeURIComponent(app.me.id)}`;
const snap = () => api(q('/api/snapshot'));
const nameOf = (s, id) => {
  const p = s.participants.find(x => x.id === id);
  if (!p) return id || 'Another lender';
  if (p.erased) return p.name;
  return (app.members[id] || {}).short || p.name;
};
const role = r => app.me.role === r;

// ------------------------------------------------------------ work queue

// workItems is what is waiting for the signed-in participant: one entry per
// action, each pointing at the invoice where it is done.
export function workItems(s) {
  const me = app.me.id;
  const out = [];
  const add = (r, text) => out.push({ r, text });
  for (const r of s.receivables) {
    const ev = s.evidence.find(e => e.id === r.pendingEvidence);
    if (ev && ev.cdtr === me) add(r, `Confirm or reject a reported payment of ${amt(ev.amt)}`);
    if (r.buyer === me && r.status === 'REGISTERED') add(r, 'Accept the invoice, or leave it unaccepted');
    if (r.buyer === me && r.status === 'ACCEPTED' && !r.pendingEvidence && r.dueDate <= today(7)) add(r, `Report payment, due ${r.dueDate}`);
    if (r.buyer === me && r.status === 'DISPUTED') add(r, 'Resolve your dispute');
    if (r.supplier === me && r.status === 'ACCEPTED' && !s.consents.some(c => c.receivableId === r.id && !c.withdrawnAt)) add(r, 'Give a lender consent, so it can be financed');
  }
  for (const c of s.claims.filter(c => c.holder === me && c.status === 'RESERVED')) {
    const r = s.receivables.find(x => x.id === c.receivableId);
    if (r) add(r, `Fund or cancel your reservation of ${amt({ ccy: c.amt.ccy, value: c.outstanding })}`);
  }
  return out;
}

function workPanel(s) {
  const items = workItems(s);
  return h('div', { class: 'panel' },
    h('h2', {}, items.length ? `Waiting for you (${items.length})` : 'Waiting for you'),
    items.length
      ? h('ul', { class: 'todo' }, items.map(({ r, text }) => h('li', {},
        h('span', {}, text, h('span', { class: 'small muted' }, `  ${r.invoiceNo || r.id}, ${amt(r.amt)}`)),
        h('a', { class: 'btn ghost', href: '#/invoices/' + r.id }, 'Open invoice'))))
      : h('p', { class: 'muted' }, 'Nothing waiting.'));
}

// ------------------------------------------------------------ overview

async function overview(work) {
  const s = await snap();
  const feed = h('ul', { class: 'feed' });
  const mine = s.receivables;
  const open = mine.filter(r => r.status === 'ACCEPTED');
  const stats = [
    ['Invoices you can see', mine.length],
    ['Accepted and open', open.length],
    ['Your claims', s.claims.filter(c => c.holder === app.me.id && (c.status === 'ACTIVE' || c.status === 'RESERVED')).length],
    ['Ledger height', s.block],
  ];
  clear(work,
    h('h1', {}, app.me.short),
    h('div', { class: 'stats' }, stats.map(([l, v]) => h('div', {}, h('b', {}, v), h('span', {}, l)))),
    summaryPanel(),
    h('div', { class: 'grid2' },
      workPanel(s),
      h('div', { class: 'panel' }, h('h2', {}, 'Recent activity'), feed,
        h('p', { class: 'small' }, h('a', { href: '#/audit' }, 'Open the full audit trail')))),
    h('h2', {}, 'Invoices'), legend(), invoiceTable(s, mine, r => { location.hash = '#/invoices/' + r.id; }));
  const load = async () => {
    const a = await api(q('/api/audit?limit=4'));
    clear(feed, a.entries.length ? a.entries.map(e => h('li', {}, prettify(e.summary), h('span', { class: 'timing' }, when(e.at)))) : h('li', {}, 'Nothing yet.'));
  };
  await load();
  every(4000, load);
}

// summaryPanel sits between the figures and the work queue, full width: one
// line until asked, then a few checked points about everything this page
// shows. It is written only on request, never on page load.
function summaryPanel() {
  if (!aiOn()) return null;
  const box = h('div');
  const btn = aiButton('Summarise my position');
  btn.addEventListener('click', async () => {
    if (await askAI(btn, box, q('/api/ai/summary'), {})) btn.lastChild.textContent = ' Summarise again';
  });
  return h('div', { class: 'panel ai-panel' },
    h('div', { class: 'ai-head' },
      h('div', {}, h('h2', {}, 'Summary'),
        h('p', { class: 'small muted' }, `What needs you and where your invoices stand, from what ${app.me.short} can see.`)),
      btn),
    box);
}

function invoiceTable(s, rows, onPick, selected) {
  if (!rows.length) return h('p', { class: 'muted' }, 'No invoices yet.');
  return h('div', { class: 'tscroll' }, h('table', {},
    h('thead', {}, h('tr', {}, h('th', {}, 'Invoice'), h('th', {}, 'Supplier → buyer'), h('th', { class: 'num' }, 'Amount'), h('th', {}, 'Status'), h('th', {}, 'Claimed'))),
    h('tbody', {}, rows.map(r => h('tr', { class: 'pick' + (r.id === selected ? ' sel' : ''), tabindex: 0, onclick: () => onPick(r), onkeydown: e => { if (e.key === 'Enter') onPick(r); } },
      h('td', {}, r.invoiceNo || r.id, h('div', { class: 'small muted' }, r.invoiceNo ? r.id : '')),
      h('td', {}, `${nameOf(s, r.supplier)} → ${nameOf(s, r.buyer)}`),
      h('td', { class: 'num' }, amt(r.amt)),
      h('td', {}, status(r.status), r.pendingEvidence ? h('div', { class: 'small' }, 'payment reported') : null),
      h('td', {}, capBar(r, s.claims), r.status === 'ACCEPTED' ? h('div', { class: 'small muted' }, `${money(r.available, r.amt.ccy)} available`) : null))))));
}

// ------------------------------------------------------------ invoices

async function invoices(work) {
  const s = await snap();
  const sel = (location.hash.match(/^#\/invoices\/([\w.-]+)/) || [])[1];
  const r = s.receivables.find(x => x.id === sel);
  const side = h('div');
  clear(work,
    h('h1', {}, navLabel('invoices')),
    h('div', { class: 'grid2' },
      h('div', {}, legend(), invoiceTable(s, s.receivables, x => { location.hash = '#/invoices/' + x.id; }, sel), role('SUPPLIER') ? registerForm(s) : null),
      side));
  if (r) detail(side, s, r); else clear(side, h('div', { class: 'panel muted' }, s.receivables.length ? 'Choose an invoice.' : 'Nothing here yet.'));
}

function registerForm(s) {
  const buyers = s.participants.filter(p => p.role === 'BUYER').map(p => ({ value: p.id, label: p.name }));
  const n = String(Date.now()).slice(-5);
  return h('div', {}, h('h2', {}, 'Register an invoice'), actionForm({
    title: 'Register invoice', fn: 'RegisterReceivable',
    fields: [
      { name: 'invoiceNo', label: 'Invoice number', value: `${app.me.short.split(' ').map(w => w[0]).join('').toUpperCase()}/2026/${n}` },
      { name: 'buyer', label: 'Buyer', type: 'select', options: buyers },
      { name: 'ccy', label: 'Currency', type: 'select', options: ['INR', 'USD'], value: 'INR' },
      { name: 'amount', label: 'Amount (₹ or US$)', type: 'money', value: '450000' },
      { name: 'issueDate', label: 'Issue date', type: 'date', value: today() },
      { name: 'dueDate', label: 'Due date', type: 'date', value: today(45) },
      { name: 'exportDate', label: 'Export date (US$ invoices only)', type: 'date', value: today(), optional: true },
    ],
    build: v => {
      const req = { buyer: v.buyer, amt: { ccy: v.ccy, value: v.amount }, issueDate: v.issueDate, dueDate: v.dueDate };
      if (v.ccy !== 'INR') req.exportDate = v.exportDate;
      return { as: app.me.id, invoiceNo: v.invoiceNo, req };
    },
    onDone: res => setTimeout(() => { location.hash = '#/invoices/' + (res.result && res.result.id); }, 900),
  }));
}

function detail(side, s, r) {
  const ccy = r.amt.ccy;
  const claims = s.claims.filter(c => c.receivableId === r.id);
  const refresh = () => setTimeout(rerender, 900);
  const rid = { receivableId: r.id };
  const tx = (req, extra = {}) => ({ as: app.me.id, req: { ...rid, ...req }, ...extra });
  const acts = [];
  const me = app.me.id;

  if (r.supplier === me) {
    if (r.status === 'REGISTERED') acts.push(actionForm({ title: 'Cancel the invoice', fn: 'CancelReceivable', danger: true, fields: [], build: () => tx({}), onDone: refresh }));
    if (r.status === 'ACCEPTED' || r.status === 'DISPUTED' || r.status === 'REGISTERED') {
      const purposes = ccy === 'INR' ? ['FINANCING', 'PLEDGE'] : ['FINANCING', 'PLEDGE', 'HEDGE'];
      acts.push(actionForm({ title: 'Give a lender consent', fn: 'GrantConsent', ccy,
        fields: [{ name: 'lender', label: 'Lender', type: 'select', options: ['bankA', 'bankB'] },
          { name: 'purposes', label: 'May claim for', type: 'checks', options: purposes, value: ['FINANCING'] },
          { name: 'days', label: 'Expires after (days)', value: '30' }],
        build: v => tx({ lender: v.lender, purposes: v.purposes, expiresAt: new Date(Date.now() + Number(v.days) * 864e5).toISOString().slice(0, 19) + 'Z' }), onDone: refresh }));
      const active = s.consents.filter(c => c.receivableId === r.id && !c.withdrawnAt);
      if (active.length) acts.push(actionForm({ title: 'Withdraw a consent', fn: 'WithdrawConsent', danger: true,
        fields: [{ name: 'lender', label: 'Lender', type: 'select', options: active.map(c => c.lender) }], build: v => tx({ lender: v.lender }), onDone: refresh }));
    }
  }
  if (r.buyer === me) {
    if (r.status === 'REGISTERED') acts.push(actionForm({ title: 'Accept the invoice', fn: 'AcceptReceivable', fields: [], open: true, build: () => tx({}), onDone: refresh }));
    if (r.status === 'ACCEPTED' && !r.pendingEvidence) {
      acts.push(actionForm({ title: 'Report payment', fn: 'ReportPayment', ccy, open: true,
        fields: [{ name: 'payee', label: 'Paid to', type: 'select', options: (r.payTo || []).map(id => ({ value: id, label: nameOf(s, id) })) },
          { name: 'source', label: 'Rail', type: 'select', options: ccy === 'INR' ? ['DOMESTIC_TRANSFER', 'MANDATE_DEBIT'] : ['CROSS_BORDER_UETR', 'EXPORT_REALISATION'] },
          { name: 'amount', label: 'Amount', type: 'money', value: String(r.amt.value / 100) },
          { name: 'reference', label: ccy === 'INR' ? 'UTR or mandate reference (blank: simulated)' : 'UETR or certificate reference (blank: simulated)', optional: true }],
        build: v => tx({ payee: v.payee, source: v.source, amt: { ccy, value: v.amount } }, v.reference ? { reference: v.reference.trim() } : {}), onDone: refresh }));
      acts.push(actionForm({ title: 'Dispute the invoice', fn: 'DisputeReceivable', danger: true, fields: [], build: () => tx({}), onDone: refresh }));
    }
    if (r.status === 'DISPUTED') acts.push(actionForm({ title: 'Resolve the dispute', fn: 'ResolveDispute', fields: [], build: () => tx({}), onDone: refresh }));
  }
  const ev = s.evidence.find(e => e.id === r.pendingEvidence);
  if (ev && ev.cdtr === me) {
    acts.push(actionForm({ title: 'Confirm the payment arrived', fn: 'ConfirmPayment', open: true, fields: [],
      note: `${nameOf(s, ev.dbtr)} reports paying ${amt(ev.amt)}.`,
      build: () => ({ as: me, req: { evidenceId: ev.id } }), onDone: refresh }));
    acts.push(actionForm({ title: 'Reject the payment evidence', fn: 'RejectPayment', danger: true, fields: [], build: () => ({ as: me, req: { evidenceId: ev.id } }), onDone: refresh }));
  }
  if (role('LENDER') && r.status === 'ACCEPTED') {
    acts.push(actionForm({ title: 'Reserve financing', fn: 'ReserveFinancing', ccy, fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(Math.floor(r.available / 200)) }], build: v => tx({ amount: v.amount }), onDone: refresh }));
    acts.push(actionForm({ title: 'Take a charge (hypothecation)', fn: 'PledgeReceivable', ccy,
      fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(Math.floor(r.available / 400)) }, { name: 'advance', label: 'Advance rate (%), private', value: '70' }],
      build: v => tx({ amount: v.amount }, { terms: { facility: 'working-capital line', advanceRatePct: v.advance } }), onDone: refresh }));
    if (ccy !== 'INR') acts.push(actionForm({ title: 'Book a hedge', fn: 'BookHedge', ccy,
      fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(Math.floor((r.fxAvailable || 0) / 200)) }, { name: 'fwd', label: 'Forward rate, private', value: '83.90' }],
      build: v => tx({ amount: v.amount }, { terms: { product: 'FX forward', forwardRate: v.fwd } }), onDone: refresh }));
  }
  for (const c of claims.filter(c => c.holder === me)) {
    const cid = { claimId: c.id };
    if (c.status === 'RESERVED') {
      acts.push(actionForm({ title: `Fund reservation ${c.id}`, fn: 'CommitReservation', ccy,
        fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(c.outstanding / 100) }, { name: 'rate', label: 'Rate (% a year), private', value: '11.25' }, { name: 'tenor', label: 'Tenor (days), private', value: '45' }],
        build: v => ({ as: me, req: { ...cid, amount: v.amount }, terms: { ratePctPa: v.rate, tenorDays: Number(v.tenor) } }), onDone: refresh }));
      acts.push(actionForm({ title: `Cancel reservation ${c.id}`, fn: 'CancelReservation', danger: true, fields: [], build: () => ({ as: me, req: cid }), onDone: refresh }));
    }
    if (c.status === 'ACTIVE' && c.type === 'FINANCING' && !c.coverClaimId) {
      const g = s.guarantees.filter(x => x.beneficiary === me && x.status === 'ACTIVE' && x.ccy === c.amt.ccy);
      if (g.length) acts.push(actionForm({ title: `Attach guarantee cover to ${c.id}`, fn: 'AttachCover', ccy,
        fields: [{ name: 'guaranteeId', label: 'Guarantee', type: 'select', options: g.map(x => ({ value: x.id, label: `${x.id} (${money(x.cover.capacity - x.cover.claimed, x.ccy)} left)` })) },
          { name: 'amount', label: 'Cover', type: 'money', value: String(Math.floor(c.outstanding / 200)) }],
        build: v => ({ as: me, req: { ...cid, guaranteeId: v.guaranteeId, amount: v.amount } }), onDone: refresh }));
    }
    if (c.status === 'ACTIVE' && c.type !== 'COVER') {
      const reasons = ['REPAID_OFF_NETWORK', 'PARTIAL_REPAYMENT', 'CREDIT_NOTE', 'WRITE_OFF', 'CORRECTION', 'FACILITY_CLOSED'];
      acts.push(actionForm({ title: `Reduce ${claimLabel(c.type)} ${c.id}`, fn: 'ReduceClaim', ccy,
        fields: [{ name: 'amount', label: 'Reduce by', type: 'money', value: String(Math.floor(c.outstanding / 400)) }, { name: 'reason', label: 'Reason', type: 'select', options: reasons }],
        build: v => ({ as: me, req: { ...cid, amount: v.amount, reason: v.reason } }), onDone: refresh }));
      acts.push(actionForm({ title: `Release ${claimLabel(c.type)} ${c.id}`, fn: 'ReleaseClaim', danger: true,
        fields: [{ name: 'reason', label: 'Reason', type: 'select', options: reasons }], build: v => ({ as: me, req: { ...cid, reason: v.reason } }), onDone: refresh }));
    }
  }

  const payBox = h('div');
  if ((r.buyer === me || r.supplier === me) && r.status !== 'CANCELLED') payPanel(payBox, side, s, r);
  const termsBox = h('div');
  const claimRows = claims.map(c => h('tr', {},
    h('td', {}, claimLabel(c.type), h('div', { class: 'small muted' }, c.id),
      c.termsHash ? h('button', { class: 'btn ghost', onclick: () => showTerms(termsBox, c) }, 'Terms') : null),
    h('td', {}, nameOf(s, c.holder)),
    h('td', { class: 'num' }, amt({ ccy: c.amt.ccy, value: c.outstanding })),
    h('td', {}, status(c.status))));

  clear(side, h('div', { class: 'panel' },
    h('h2', {}, r.invoiceNo || r.id),
    h('p', { class: 'small muted' }, `${nameOf(s, r.supplier)} to ${nameOf(s, r.buyer)}, issued ${r.issueDate}, due ${r.dueDate}${r.realisationDue ? `, proceeds due by ${r.realisationDue}` : ''}`),
    h('div', { class: 'stats' }, h('div', {}, h('b', {}, amt(r.amt)), h('span', {}, 'invoice')), h('div', {}, h('b', {}, money(r.available, ccy)), h('span', {}, 'available')), h('div', {}, status(r.status))),
    capBar(r, s.claims, { big: true }),
    r.fxExposure ? h('div', {}, h('p', { class: 'small muted' }, `Unhedged: ${money(r.fxAvailable, ccy)}`), capBar(r, s.claims, { bucket: 'fx' })) : null,
    claims.length ? h('div', { class: 'tscroll' }, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Claim'), h('th', {}, 'Holder'), h('th', { class: 'num' }, 'Outstanding'), h('th', {}, 'Status'))), h('tbody', {}, claimRows)))
      : h('p', { class: 'small muted' }, 'No claims of yours.'),
    termsBox,
    payBox,
    h('details', {}, h('summary', { class: 'small' }, 'What the ledger holds for this invoice'),
      h('div', { class: 'mono' }, `fingerprint ${r.fingerprint}`), h('div', { class: 'mono' }, `document ${r.docDigest}`), h('div', { class: 'mono' }, `version ${r.version}, last written by ${r.updatedTx}`),
      h('button', { class: 'btn ghost', onclick: () => showDoc(side, r) }, 'Open the off-ledger document'))),
    h('h2', {}, 'What you can do'),
    outcome(takeFlash()),
    acts.length ? h('div', { class: 'actions' }, acts) : h('p', { class: 'muted' }, 'Nothing to do here.'));
}

// payPanel says whom the invoice is owed to and how to pay it, by the rule
// the chaincode applies when the payment is reported. The supplier also
// sees who holds what.
async function payPanel(box, side, s, r) {
  let p;
  try { p = await api(q(`/api/pay/${r.id}`)); } catch (e) { return void clear(box, h('p', { class: 'small muted' }, e.message)); }
  const name = id => p.names[id] || nameOf(s, id);
  const sel = side.querySelector('select[name=payee]');
  if (sel) sel.value = p.payee;
  const acct = p.account;
  const row = (k, v) => h('tr', {}, h('td', { class: 'small muted' }, k), h('td', { class: 'mono' }, v));
  const done = r.status === 'PAID';
  const holders = [...p.financiers, ...p.charges];
  clear(box, h('div', { class: 'pay' + (p.assigned ? ' assigned' : '') },
    h('div', { class: 'small muted' }, done ? 'Owed to' : app.me.id === r.buyer ? 'Pay this invoice to' : 'Your buyer pays this invoice to'),
    h('div', { class: 'payee' }, name(p.payee), h('span', { class: 'tag' }, p.assigned ? 'financed: owed to the financier' : 'not financed: owed to the supplier')),
    h('p', { class: 'small' }, p.note),
    done ? null : h('table', { class: 'acct' }, h('tbody', {},
      row('Amount', amt(p.amount)), row('Account', acct.accountNumber), row('IFSC', acct.ifsc), row('Reference to quote', p.reference))),
    done ? null : h('p', { class: 'small muted' }, 'Simulated collection account, one per invoice, in the payee\'s name. Not a real account.'),
    !done && p.payable ? h('div', {}, h('div', { class: 'small muted' }, 'Rails, and the evidence each gives the network'),
      h('ul', { class: 'rails' }, p.rails.map(x => h('li', {}, h('b', {}, x.name), ` → ${x.evidence}`,
        x.note ? h('div', { class: 'small muted' }, x.note) : null,
        x.intent ? h('div', { class: 'mono small' }, x.intent) : null)))) : null,
    !p.payable && !done ? h('p', { class: 'small' }, p.why) : null,
    holders.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Lender'), h('th', {}, 'Holds'), h('th', { class: 'num' }, 'Outstanding'))),
      h('tbody', {}, holders.map(x => h('tr', {}, h('td', {}, name(x.holder)), h('td', {}, claimLabel(x.type)), h('td', { class: 'num' }, money(x.outstanding, p.amount.ccy))))),
      p.assigned ? h('tfoot', {}, h('tr', {}, h('td', { colspan: 2 }, 'Owed on to you after financing'), h('td', { class: 'num' }, money(p.toSupplier, p.amount.ccy)))) : null) : null));
}

async function showTerms(box, c) {
  const t = await api(q(`/api/terms/${c.id}`));
  clear(box, h('div', { class: 'outcome' }, h('b', {}, `Private terms of ${c.id}`),
    h('p', { class: 'small' }, t.note),
    h('table', {}, h('tbody', {}, t.orgs.map(o => h('tr', {},
      h('td', {}, o.name), h('td', {}, o.member ? 'member of ' + t.collection : 'not a member'),
      h('td', {}, o.value ? h('span', { class: 'mono' }, JSON.stringify(o.value)) : o.valueHash ? h('span', { class: 'mono' }, 'hash only ' + o.valueHash.slice(0, 16) + '…') : o.member ? 'held, not shown to you' : '—'),
      h('td', {}, o.matchesLedgerHash === true ? 'matches the ledger hash' : '')))))));
}

async function showDoc(side, r) {
  const d = await api(q(`/api/document/${r.docDigest}`));
  side.append(h('div', { class: 'outcome' }, h('p', { class: 'small' }, d.note), h('pre', { class: 'mono' }, JSON.stringify(d.document, null, 2))));
}

// ------------------------------------------------------------ capacity

async function capacity(work) {
  const s = await snap();
  const msmes = s.participants.filter(p => p.role === 'SUPPLIER');
  if (!role('SUPPLIER') && !role('LENDER')) {
    return void clear(work, h('h1', {}, 'Capacity estimate'), h('p', { class: 'lede' }, 'Only for an MSME and its lenders.'));
  }
  const pick = h('select', {}, (role('SUPPLIER') ? msmes.filter(m => m.id === app.me.id) : msmes).map(m => h('option', { value: m.id }, m.name)));
  const box = h('div');
  const stress = { defaultGroup: false, noGuarantor: false, inrBps: '0', sectorShockBps: '0' };
  const tog = (k, label) => h('label', {}, h('input', { type: 'checkbox', onchange: e => { stress[k] = e.target.checked; run(); } }), label);
  const inr = h('select', { onchange: e => { stress.inrBps = e.target.value; run(); } }, [['0', 'No INR stress'], ['500', 'INR 5% stronger'], ['1000', 'INR 10% stronger']].map(([v, l]) => h('option', { value: v }, l)));
  const sec = h('select', { onchange: e => { stress.sectorShockBps = e.target.value; run(); } }, [['0', 'No sector shock'], ['1500', 'Largest sector +15% haircut']].map(([v, l]) => h('option', { value: v }, l)));
  pick.addEventListener('change', () => run());
  clear(work, h('h1', {}, navLabel('capacity')),
    h('div', { class: 'row' }, h('label', {}, 'MSME', pick), h('label', {}, 'INR', inr), h('label', {}, 'Sector', sec),
      h('div', { class: 'checks' }, tog('defaultGroup', 'Largest buyer group defaults'), tog('noGuarantor', 'Guarantor unavailable'))),
    box);
  async function run() {
    const p = new URLSearchParams({ msme: pick.value, inrBps: stress.inrBps, sectorShockBps: stress.sectorShockBps });
    if (stress.defaultGroup) p.set('defaultGroup', '1');
    if (stress.noGuarantor) p.set('noGuarantor', '1');
    try {
      const { result: r, codes } = await api(q('/api/estimate?' + p));
      clear(box, estimateView(r, codes));
    } catch (e) { clear(box, h('p', {}, e.message)); }
  }
  await run();
}

// waterfall draws steps of { label, amount, total, code }: totals from zero,
// the rest as changes from the running total.
function waterfall(steps, codes = {}) {
  const scale = Math.max(...steps.map(x => Math.abs(x.amount)), 1);
  let run = 0;
  return h('div', { class: 'panel wf' }, steps.map(st => {
    let left, width;
    if (st.total) { run = st.amount; left = 0; width = st.amount; }
    else if (st.amount < 0) { left = run + st.amount; width = -st.amount; run += st.amount; }
    else { left = run; width = st.amount; run += st.amount; }
    if (!st.total && st.amount === 0) return null;
    return h('div', { class: 'ln ' + (st.total ? 'tot' : st.amount < 0 ? 'neg' : 'pos') },
      h('span', { title: st.code ? codes[st.code] : '' }, st.label),
      h('div', { class: 'bar' }, h('i', { style: { left: (100 * Math.max(left, 0) / scale) + '%', width: (100 * Math.abs(width) / scale) + '%' } })),
      h('span', { class: 'amt' }, money(st.amount)));
  }));
}

function estimateView(r, codes) {
  return h('div', {},
    h('div', { class: 'grid2' },
      h('div', { class: 'panel' }, h('div', { class: 'small muted' }, 'Indicative estimate'), h('div', { class: 'est' }, money(r.estimate)), status(r.status),
        h('p', { class: 'small' }, r.disclaimer),
        h('p', { class: 'small muted' }, `Model ${r.modelVersion}, ledger block ${r.ledgerBlock}, as of ${r.asOf}`),
        h('div', { class: 'mono' }, 'inputs ' + r.inputsHash), h('div', { class: 'mono' }, 'result ' + r.resultHash)),
      h('div', { class: 'panel' }, h('b', {}, 'Needs a person to look at'),
        r.review.length ? h('ul', {}, r.review.map(x => h('li', { class: 'small' }, x.message))) : h('p', { class: 'small muted' }, 'Nothing flagged.'))),
    h('h2', {}, 'How the estimate is built'),
    waterfall(r.waterfall, codes),
    h('h2', {}, 'Reasons, largest effect first'),
    h('table', {}, h('tbody', {}, r.reasons.map(x => h('tr', {}, h('td', {}, h('span', { class: 'code' }, x.code)), h('td', {}, x.message), h('td', { class: 'num' }, x.impact ? money(x.impact) : ''))))),
    h('h2', {}, 'Invoice by invoice'),
    h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Invoice'), h('th', {}, 'Buyer group'), h('th', { class: 'num' }, 'Open (₹)'), h('th', { class: 'num' }, 'Haircut'), h('th', { class: 'num' }, 'Lendable'), h('th', {}, 'Why'))),
      h('tbody', {}, r.lines.map(l => h('tr', {}, h('td', {}, l.receivableId, h('div', { class: 'small muted' }, l.ccy)), h('td', {}, l.group),
        h('td', { class: 'num' }, money(l.openInr)), h('td', { class: 'num' }, l.excluded ? 'excluded' : (l.haircutBps / 100).toFixed(1) + '%'),
        h('td', { class: 'num' }, money(l.lendable)), h('td', { class: 'small' }, l.codes.join(', ')))))));
}

// ------------------------------------------------------------ working capital

const insightFor = (msme, extra = {}) => api(q('/api/insight?' + new URLSearchParams({ msme, ...extra })));
const pct = bps => (bps / 100).toFixed(bps % 100 ? 2 : 0) + '%';
const countKeys = new Set(['refusals', 'lenders', 'disputed', 'open', 'overdue']);
const figure = (k, v) => countKeys.has(k) ? String(v) : money(Math.round(v / 100) * 100);
const figureOrder = ['refusals', 'lenders', 'issued', 'declared', 'recent', 'monthlyBefore', 'disputed', 'open', 'overdue', 'value'];
const figureLabels = { refusals: 'refused requests', lenders: 'lenders', issued: 'invoiced, last 12 months', declared: 'declared turnover',
  recent: 'last 30 days', monthlyBefore: 'monthly average before', disputed: 'disputed', open: 'open', overdue: 'overdue', value: 'overdue value' };

// drawing is a working-capital banker's page: the drawing power of a cash
// credit line from the MSME's invoices on the network, then its track
// record and early warnings.
async function drawing(work) {
  const s = await snap();
  const msmes = s.participants.filter(p => p.role === 'SUPPLIER');
  const pick = h('select', {}, msmes.map(m => h('option', { value: m.id }, m.name)));
  const margin = h('input', { value: '25', inputmode: 'decimal', size: 4 });
  const age = h('input', { value: '90', inputmode: 'numeric', size: 4 });
  const declared = h('input', { inputmode: 'decimal', size: 12, placeholder: 'from the statement' });
  const box = h('div');
  let declaredFor = null;
  for (const el of [pick, margin, age, declared]) el.addEventListener('change', () => run());
  clear(work, h('h1', {}, navLabel('drawing')),
    h('p', { class: 'lede' }, 'Drawing power for a cash-credit line, from the MSME\'s invoices on the network instead of its monthly book-debt statement. Value another lender has claimed is taken out, because the network shows it.'),
    h('div', { class: 'row' }, h('label', {}, 'MSME', pick), h('label', {}, 'Margin (%)', margin), h('label', {}, 'Max invoice age (days)', age),
      h('label', {}, 'Book debts in the latest statement (₹)', declared)),
    box);
  async function run() {
    if (declaredFor !== pick.value) { declared.value = ''; declaredFor = pick.value; }
    const p = { marginBps: String(Math.round(Number(margin.value) * 100) || 0), maxAgeDays: age.value || '0' };
    if (declared.value) p.declared = String(toMinor(declared.value));
    let v;
    try { v = await insightFor(pick.value, p); } catch (e) {
      return void clear(box, h('div', { class: 'panel' }, h('p', {}, e.message),
        h('p', { class: 'small muted' }, 'A lender sees an MSME here once the MSME gives it consent on at least one invoice.')));
    }
    if (!declared.value) declared.value = String(v.statement.bookDebts / 100);
    clear(box, dpView(v, pick.value, run), recordView(v), signalsView(v));
  }
  await run();
}

function dpView(v, msme, run) {
  const d = v.drawingPower;
  const name = id => v.names[id] || 'Another participant';
  const steps = [];
  if (d.declared > d.verified) steps.push({ label: 'Book debts in the statement', amount: d.declared, total: true },
    { label: 'Not on the network, or not opened to you', amount: -d.notOnNetwork });
  steps.push({ label: 'Open invoices the network shows you', amount: d.verified, total: true },
    { label: 'Financed or charged by other lenders', amount: -d.claimedByOthers },
    { label: 'Your own invoice financing (funded separately)', amount: -d.ownFinancing },
    { label: 'Not eligible (see the table)', amount: -d.ineligible },
    { label: 'Eligible book debts', amount: d.eligible, total: true },
    { label: `Margin ${pct(d.params.marginBps)}`, amount: -d.margin },
    { label: 'Drawing power', amount: d.drawingPower, total: true });
  const out = h('div');
  const charge = h('button', { class: 'btn', disabled: d.chargeable <= 0 }, `Take a charge on the ${money(d.chargeable)} unclaimed`);
  charge.addEventListener('click', async () => {
    charge.disabled = true; charge.textContent = 'Sending to the network…';
    try {
      const res = await api('/api/charge', { body: { as: app.me.id, msme, marginBps: d.params.marginBps } });
      clear(out, h('p', { class: 'small muted' }, res.note), h('table', {}, h('tbody', {}, res.charges.map(c => h('tr', {},
        h('td', {}, c.receivableId), h('td', { class: 'num' }, money(c.amount)), h('td', {}, outcome(c)))))));
      setTimeout(run, 4000);
    } catch (e) { clear(out, h('p', { class: 'small' }, e.message)); charge.disabled = false; }
  });
  const gap = d.declared > 0 && d.notOnNetwork > 0;
  return h('div', {},
    h('div', { class: 'grid2' },
      h('div', { class: 'panel' }, h('div', { class: 'small muted' }, 'Drawing power from the network'), h('div', { class: 'est' }, money(d.drawingPower)),
        h('div', { class: 'stats' },
          h('div', {}, h('b', {}, money(d.secured)), h('span', {}, 'secured by your charges on the ledger')),
          h('div', {}, h('b', {}, money(d.unsecured)), h('span', {}, 'unclaimed: another lender could claim it first'))),
        h('p', { class: 'small' }, 'A charge on the ledger reserves the value: any later claim, by any lender, that would exceed the invoice is refused. Without one, this drawing power holds only for today.'),
        h('div', {}, charge), out,
        h('p', { class: 'small muted' }, `Ledger block ${v.block}, ${v.viewOrg}'s own database, as of ${d.asOf}. Margin and age limit are the bank's policy inputs; the defaults are illustrative.`)),
      h('div', { class: 'panel' + (gap ? ' flag' : '') }, h('b', {}, 'Statement against the network'),
        d.declared ? h('div', { class: 'stats' },
          h('div', {}, h('b', {}, money(d.declared)), h('span', {}, 'declared in the statement')),
          h('div', {}, h('b', {}, money(d.verified)), h('span', {}, 'shown on the network'))) : h('p', { class: 'small muted' }, 'No statement entered.'),
        gap ? h('p', { class: 'small' }, `${money(d.notOnNetwork)} of the declared book debts is not on the network, or the MSME has not opened it to you. Ask for those invoices to be registered and accepted, or leave them out of drawing power.`)
          : d.declared ? h('p', { class: 'small' }, 'The network shows at least what the statement declares.') : null,
        d.foreignSkipped ? h('p', { class: 'small muted' }, `${d.foreignSkipped} foreign-currency invoice(s) left out: a domestic cash-credit line does not draw on them.`) : null,
        h('p', { class: 'small muted' }, v.notes.turnover))),
    h('h2', {}, 'How the drawing power is built'),
    waterfall(steps),
    h('h2', {}, 'Invoice by invoice'),
    d.lines.length ? h('div', { class: 'tscroll' }, h('table', {},
      h('thead', {}, h('tr', {}, h('th', {}, 'Invoice'), h('th', {}, 'Buyer'), h('th', { class: 'num' }, 'Value'), h('th', { class: 'num' }, 'Others\' claims'), h('th', { class: 'num' }, 'Your financing'),
        h('th', { class: 'num' }, 'Your charge'), h('th', { class: 'num' }, 'Unclaimed'), h('th', { class: 'num' }, 'Eligible'), h('th', {}, 'Why not'))),
      h('tbody', {}, d.lines.map(l => h('tr', {},
        h('td', {}, h('a', { href: '#/invoices/' + l.receivableId }, (v.invoiceNos || {})[l.receivableId] || l.receivableId), h('div', { class: 'small muted' }, `due ${l.dueDate}`)),
        h('td', {}, name(l.buyerId)), h('td', { class: 'num' }, money(l.amount)), h('td', { class: 'num' }, money(l.claimedByOthers)),
        h('td', { class: 'num' }, money(l.ownFinancing)), h('td', { class: 'num' }, money(l.charged)), h('td', { class: 'num' }, money(l.unclaimed)),
        h('td', { class: 'num' }, money(l.eligible)), h('td', { class: 'small' }, l.excluded || '')))))) : h('p', { class: 'muted' }, 'The MSME has opened no invoices to you.'));
}

function recordView(v) {
  const r = v.record;
  const stat = (b, label) => h('div', {}, h('b', {}, b), h('span', {}, label));
  return h('div', {},
    h('h2', {}, `Track record: ${v.msmeName || r.msme}`),
    h('div', { class: 'panel' },
      h('div', { class: 'stats' },
        stat(r.invoices, r.since ? `invoices since ${r.since}` : 'invoices'),
        stat(money(r.value), 'invoiced (INR)'),
        stat(r.accepted, 'accepted by buyers'),
        stat(`${r.onTime} of ${r.paid}`, 'paid on time, confirmed on the network'),
        r.late ? stat(r.lateDays + ' days', `average delay, ${r.late} paid late`) : null,
        stat(r.overdue, 'overdue now'),
        stat(r.disputed, 'disputed now'),
        stat(`${r.repaid} of ${r.financed}`, 'financings repaid through the network'),
        stat(money(r.openClaims), 'financing and charges open now'),
        stat(r.overClaimed, 'invoices ever claimed beyond their value')),
      r.foreign ? h('p', { class: 'small muted' }, `${r.foreign} foreign-currency invoice(s) counted, not in the INR total.`) : null,
      h('p', { class: 'small' }, v.notes.record),
      v.sharedWith && v.sharedWith.length ? h('p', { class: 'small muted' }, 'Shared now with: ' + v.sharedWith.map(id => v.names[id] || id).join(', ')) : null));
}

function signalsView(v) {
  return h('div', {},
    h('h2', {}, `Early warnings (${v.signals.length})`),
    v.signals.length ? h('div', { class: 'signals' }, v.signals.map(x => h('div', { class: 'panel sig ' + x.severity },
      h('div', {}, h('span', { class: 'status s-' + (x.severity === 'HIGH' ? 'DISPUTED' : 'REGISTERED') }, x.severity), ' ',
        h('b', {}, x.title + (x.subject ? ': ' + (v.names[x.subject] || x.subject) : ''))),
      h('p', { class: 'small' }, x.detail),
      h('div', { class: 'stats' }, figureOrder.filter(k => k in x.figures).map(k => [k, x.figures[k]]).map(([k, n]) => h('div', {}, h('b', {}, figure(k, n)), h('span', {}, figureLabels[k] || k)))),
      h('span', { class: 'code' }, x.code)))) : h('p', { class: 'muted' }, 'No warnings.'),
    h('p', { class: 'small muted' }, v.notes.signals));
}

// record is the MSME's own view of what its lenders see.
async function record(work) {
  const v = await insightFor(app.me.id);
  clear(work, h('h1', {}, navLabel('record')),
    h('p', { class: 'lede' }, 'Your history on the network, counted from the ledger rather than typed in. Lenders you give consent to see this page and the warnings below; nobody else does.'),
    recordView(v), signalsView(v));
}

// ------------------------------------------------------------ demo

// Demo mode sets up three scenarios; the presenter makes the deciding claim
// by hand, signed in as BankB. Amounts and clicks come from the server.
const scenarioTitles = { 1: 'Accepted', 2: 'Refused', 3: 'Export' };

async function demo(work) {
  const msg = h('p', { class: 'muted small' });
  const grid = h('div', { class: 'scen' });
  const buttons = [];
  let state = {};
  const setUp = async (id, b) => {
    buttons.forEach(x => { x.disabled = true; });
    const label = b.textContent;
    b.textContent = 'Setting up…';
    msg.textContent = '';
    try {
      state = (await api('/api/demo/' + id, { method: 'POST' })).scenarios;
    } catch (e) { msg.textContent = e.message; }
    b.textContent = label;
    buttons.forEach(x => { x.disabled = false; });
    draw();
  };
  const all = h('button', { class: 'btn' }, 'Set up all three');
  all.addEventListener('click', () => setUp('all', all));
  const draw = () => {
    buttons.length = 0;
    buttons.push(all);
    clear(grid, Object.keys(scenarioTitles).map(id => {
      const info = state[id];
      const b = h('button', { class: 'btn ghost' }, info.receivableId ? 'Set up again' : 'Set up');
      b.addEventListener('click', () => setUp(id, b));
      buttons.push(b);
      return scenarioCard(id, info, b);
    }));
  };
  clear(work, h('div', { class: 'demo-head' }, h('h1', {}, 'Demo mode'), all), msg, grid);
  state = (await api('/api/demo')).scenarios;
  draw();
}

// scenarioCard draws the invoice as a bar: BankA's claim in blue, then
// BankB's first ask, green when it fits; when it does not, red up to the
// invoice's end (the dark line) and striped past it.
function scenarioCard(id, info, setUpButton) {
  const ccy = info.amt.ccy;
  const total = info.amt.value;
  const held = info.holding.value;
  const ask = info.moves[0].amt.value;
  const scale = Math.max(total, held + ask);
  const pct = v => (100 * v / scale) + '%';
  const fits = held + ask <= total;
  const seg = (cls, from, width) => h('i', { class: cls, style: { left: pct(from), width: pct(width) } });
  const bar = h('div', { class: 'dbar', role: 'img', 'aria-label': `Invoice ${money(total, ccy)}; BankA holds ${money(held, ccy)}; BankB asks ${money(ask, ccy)}, which ${fits ? 'fits' : 'does not fit'}` },
    h('div', { class: 'inv', style: { width: pct(total) } }),
    seg('held', 0, held),
    fits ? seg('fits', held, ask) : [seg('over', held, total - held), seg('spill', total, held + ask - total)],
    fits ? null : h('i', { class: 'end', style: { left: `calc(${pct(total)} - 1px)` } }));
  let left = total - held;
  const moves = info.moves.map(m => {
    const ok = m.expect === 'COMMITTED';
    if (ok) left -= m.amt.value;
    return h('li', {}, h('span', {}, `${m.action} ${money(m.amt.value, ccy)}`),
      h('span', { class: 'verdict ' + (ok ? 'yes' : 'no'), title: m.expect }, ok ? 'Accepted' : 'Refused'));
  });
  return h('div', { class: 'panel scard' },
    h('div', { class: 'scard-head' }, h('h2', {}, scenarioTitles[id]), setUpButton),
    bar,
    h('div', { class: 'dkey' },
      h('span', {}, h('i', { class: 'held' }), `BankA ${money(held, ccy)}`),
      h('span', {}, h('i', { class: fits ? 'fits' : 'over' }), `BankB ${money(ask, ccy)}`),
      h('span', { class: 'of' }, `of ${money(total, ccy)}`)),
    h('ol', { class: 'moves' }, moves),
    aiOn() && info.moves.some(m => m.expect !== 'COMMITTED')
      ? h('p', { class: 'small muted' }, h('span', { class: 'ai-tag' }, 'AI'), ' After the refusal, click Explain this refusal.')
      : null,
    info.receivableId
      ? h('div', { class: 'scard-go' }, h('span', { class: 'small muted' }, info.invoiceNo),
        h('button', { class: 'btn', onclick: () => openAs('bankB', '#/invoices/' + info.receivableId) }, 'Open as BankB'))
      : null);
}

// ------------------------------------------------------------ audit

async function audit(work) {
  const box = h('div'), rej = h('div');
  clear(work, h('h1', {}, navLabel('audit')),
    h('p', { class: 'lede' }, 'Every committed change, newest first.'),
    box, h('h2', {}, 'Refused and invalid attempts'), rej);
  const load = async () => {
    const [a, r] = await Promise.all([api(q('/api/audit?limit=80')), api(q('/api/rejections?limit=50'))]);
    clear(box, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Block'), h('th', {}, 'When'), h('th', {}, 'Function'), h('th', {}, 'What happened'), h('th', {}, 'Records'))),
      h('tbody', {}, a.entries.map(e => h('tr', {}, h('td', {}, e.block), h('td', { class: 'small' }, when(e.at)), h('td', { class: 'code' }, e.fn),
        h('td', {}, prettify(e.summary), h('div', { class: 'mono muted' }, e.txId)), h('td', { class: 'small' }, (e.changes || []).map(c => h('div', {}, `${c.action.toLowerCase()} ${c.doc} v${c.version}`))))))));
    const refused = r.entries || [];
    clear(rej, refused.length ? h('table', {}, h('tbody', {}, refused.map(x => h('tr', {}, h('td', { class: 'small' }, when(x.at)), h('td', { class: 'code' }, x.fn),
      h('td', {}, h('span', { class: 'stamp ' + x.outcome }, x.outcome)), h('td', { class: 'code' }, x.code), h('td', { class: 'small' }, x.detail)))))
      : h('p', { class: 'muted' }, 'None yet.'));
  };
  await load();
  every(6000, load);
}

// ------------------------------------------------------------ network

async function network(work) {
  const box = h('div');
  clear(work, h('h1', {}, navLabel('network')),
    h('p', { class: 'lede' }, 'Four organisations, three orderers.'), box);
  const load = async () => {
    const n = await api('/api/network');
    clear(box,
      h('div', { class: 'nodes' }, n.orgs.map(o => h('div', { class: 'panel' }, h('b', {}, o.name), h('div', { class: 'small muted' }, o.msp),
        h('div', { class: 'stats' }, h('div', {}, h('b', {}, o.height), h('span', {}, 'last block in its database'))),
        h('div', { class: 'small' }, h('span', { class: 'dot' + (o.stateDatabase === 'up' ? ' up' : '') }), 'YugabyteDB'),
        Object.entries(o.nodes).map(([addr, up]) => h('div', { class: 'small' }, h('span', { class: 'dot' + (up ? ' up' : '') }), addr.replace(/:\d+$/, '')))))),
      h('h2', {}, 'Ordering service'),
      h('div', { class: 'panel' }, Object.entries(n.orderers).map(([addr, up]) => h('div', {}, h('span', { class: 'dot' + (up ? ' up' : '') }), addr)),
        h('p', {}, `${n.raft.up} of ${n.raft.of} orderers up: ${n.raft.writesPossible ? 'writes can be ordered' : 'no majority, writes will fail'}.`)));
  };
  await load();
  every(3000, load);
}

export const pages = { overview, invoices, capacity, drawing, record, demo, audit, network };
