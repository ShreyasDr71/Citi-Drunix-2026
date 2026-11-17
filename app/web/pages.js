// The console's pages. Each reads from the signed-in participant's own
// organisation's database, through the API's need-to-know views.
import { h, clear, api, stream, money, amt, when, today, status, prettify } from './lib.js';
import { capBar, legend, outcome, actionForm, claimLabel } from './parts.js';
import { app, every, rerender, navLabel } from './app.js';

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
      : h('p', { class: 'muted' }, 'Nothing needs you right now. Everything you can act on is listed here as it comes up.'));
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
    h('h1', {}, `Good to see you, ${app.me.short}`),
    h('p', { class: 'lede' }, app.me.blurb),
    h('div', { class: 'stats' }, stats.map(([l, v]) => h('div', {}, h('b', {}, v), h('span', {}, l)))),
    h('div', { class: 'grid2' },
      workPanel(s),
      h('div', { class: 'panel' }, h('h2', {}, 'Recent activity'), feed,
        h('p', { class: 'small' }, h('a', { href: '#/audit' }, 'Open the full audit trail')))),
    h('h2', {}, 'Invoices'), legend(), invoiceTable(s, mine, r => { location.hash = '#/invoices/' + r.id; }),
    h('p', { class: 'note' }, s.note));
  const load = async () => {
    const a = await api(q('/api/audit?limit=6'));
    clear(feed, a.entries.length ? a.entries.map(e => h('li', {}, prettify(e.summary), h('span', { class: 'timing' }, `${when(e.at)}, block ${e.block}, ${e.fn}`))) : h('li', {}, 'Nothing yet.'));
  };
  await load();
  every(4000, load);
}

function invoiceTable(s, rows, onPick, selected) {
  if (!rows.length) return h('p', { class: 'muted' }, app.me.role === 'LENDER' ? 'No supplier has consented to you on any invoice yet.' : 'No invoices to show for this participant.');
  return h('table', {},
    h('thead', {}, h('tr', {}, h('th', {}, 'Invoice'), h('th', {}, 'Supplier → buyer'), h('th', { class: 'num' }, 'Amount'), h('th', {}, 'Due'), h('th', {}, 'Status'), h('th', {}, 'Claimed'))),
    h('tbody', {}, rows.map(r => h('tr', { class: 'pick' + (r.id === selected ? ' sel' : ''), tabindex: 0, onclick: () => onPick(r), onkeydown: e => { if (e.key === 'Enter') onPick(r); } },
      h('td', {}, r.invoiceNo || r.id, h('div', { class: 'small muted' }, r.invoiceNo ? r.id : '')),
      h('td', {}, `${nameOf(s, r.supplier)} → ${nameOf(s, r.buyer)}`),
      h('td', { class: 'num' }, amt(r.amt)),
      h('td', { class: 'nw' }, r.dueDate),
      h('td', {}, status(r.status), r.pendingEvidence ? h('div', { class: 'small' }, 'payment reported') : null),
      h('td', {}, capBar(r, s.claims), r.status === 'ACCEPTED' ? h('div', { class: 'small muted' }, `${money(r.available, r.amt.ccy)} available`) : null)))));
}

// ------------------------------------------------------------ invoices

const invoiceLede = {
  SUPPLIER: 'Your invoices and every claim on them. Choose one to see who holds what, and what you can do.',
  BUYER: 'Invoices addressed to you. Choose one to accept it, report a payment or raise a dispute.',
  LENDER: 'Invoices whose supplier has consented to you. You see what is still available on each, and only your own claims.',
};

async function invoices(work) {
  const s = await snap();
  const sel = (location.hash.match(/^#\/invoices\/([\w.-]+)/) || [])[1];
  const r = s.receivables.find(x => x.id === sel);
  const side = h('div');
  clear(work,
    h('h1', {}, navLabel('invoices')),
    h('p', { class: 'lede' }, (invoiceLede[app.me.role] || 'Choose an invoice to see every claim on it.') + ' The bar is the invoice; claims fill it and can never overflow it.'),
    h('div', { class: 'grid2' },
      h('div', {}, legend(), invoiceTable(s, s.receivables, x => { location.hash = '#/invoices/' + x.id; }, sel), role('SUPPLIER') ? registerForm(s) : null),
      side));
  if (r) detail(side, s, r); else clear(side, h('div', { class: 'panel muted' }, s.receivables.length ? (sel ? 'That invoice is not visible to this participant. Choose one from the list.' : 'Choose an invoice from the list to see its claims and what you can do.') : 'Nothing to show yet.'));
}

function registerForm(s) {
  const buyers = s.participants.filter(p => p.role === 'BUYER').map(p => ({ value: p.id, label: p.name }));
  const n = String(Date.now()).slice(-5);
  return h('div', {}, h('h2', {}, 'Register an invoice'), actionForm({
    title: 'Register invoice', fn: 'RegisterReceivable',
    note: 'The invoice number and your GSTIN stay off-ledger. The ledger gets a keyed fingerprint, so the same invoice cannot be registered twice, and the digest of the document.',
    fields: [
      { name: 'invoiceNo', label: 'Invoice number', value: `${app.me.short.slice(0, 3).toUpperCase()}/2026/${n}` },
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
        note: 'Consent names one lender, what it may claim for, and when it expires. You can withdraw it; existing claims stand.',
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
        note: 'You record evidence that you paid on another rail. The payee confirms it; only then are claims released. Capital Jaal never moves money.',
        fields: [{ name: 'payee', label: 'Paid to', type: 'select', options: (r.payTo || []).map(id => ({ value: id, label: nameOf(s, id) })) },
          { name: 'source', label: 'Rail', type: 'select', options: ccy === 'INR' ? ['DOMESTIC_TRANSFER', 'MANDATE_DEBIT'] : ['CROSS_BORDER_UETR', 'EXPORT_REALISATION'] },
          { name: 'amount', label: 'Amount', type: 'money', value: String(r.amt.value / 100) }],
        build: v => tx({ payee: v.payee, source: v.source, amt: { ccy, value: v.amount } }), onDone: refresh }));
      acts.push(actionForm({ title: 'Dispute the invoice', fn: 'DisputeReceivable', danger: true, fields: [], build: () => tx({}), onDone: refresh }));
    }
    if (r.status === 'DISPUTED') acts.push(actionForm({ title: 'Resolve the dispute', fn: 'ResolveDispute', fields: [], build: () => tx({}), onDone: refresh }));
  }
  const ev = s.evidence.find(e => e.id === r.pendingEvidence);
  if (ev && ev.cdtr === me) {
    acts.push(actionForm({ title: 'Confirm the payment arrived', fn: 'ConfirmPayment', open: true, fields: [],
      note: `${nameOf(s, ev.dbtr)} reports paying ${amt(ev.amt)} by ${ev.source.toLowerCase().replace(/_/g, ' ')}. Confirming releases every claim on this invoice in one transaction.`,
      build: () => ({ as: me, req: { evidenceId: ev.id } }), onDone: refresh }));
    acts.push(actionForm({ title: 'Reject the payment evidence', fn: 'RejectPayment', danger: true, fields: [], build: () => ({ as: me, req: { evidenceId: ev.id } }), onDone: refresh }));
  }
  if (role('LENDER') && r.status === 'ACCEPTED') {
    acts.push(actionForm({ title: 'Reserve financing', fn: 'ReserveFinancing', ccy, fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(Math.floor(r.available / 200)) }],
      note: 'Holds the amount for you while you decide. It expires on its own.', build: v => tx({ amount: v.amount }), onDone: refresh }));
    acts.push(actionForm({ title: 'Take a charge (hypothecation)', fn: 'PledgeReceivable', ccy,
      fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(Math.floor(r.available / 400)) }, { name: 'advance', label: 'Advance rate (%), private', value: '70' }],
      note: 'The invoice hypothecated as security for a credit line. It draws on the same value as financing.',
      build: v => tx({ amount: v.amount }, { terms: { facility: 'working-capital line', advanceRatePct: v.advance } }), onDone: refresh }));
    if (ccy !== 'INR') acts.push(actionForm({ title: 'Book a hedge', fn: 'BookHedge', ccy,
      fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(Math.floor((r.fxAvailable || 0) / 200)) }, { name: 'fwd', label: 'Forward rate, private', value: '83.90' }],
      note: 'An FX forward against the invoice\'s exposure. Across all banks, hedges can never exceed it.',
      build: v => tx({ amount: v.amount }, { terms: { product: 'FX forward', forwardRate: v.fwd } }), onDone: refresh }));
  }
  for (const c of claims.filter(c => c.holder === me)) {
    const cid = { claimId: c.id };
    if (c.status === 'RESERVED') {
      acts.push(actionForm({ title: `Fund reservation ${c.id}`, fn: 'CommitReservation', ccy,
        fields: [{ name: 'amount', label: 'Amount', type: 'money', value: String(c.outstanding / 100) }, { name: 'rate', label: 'Rate (% a year), private', value: '11.25' }, { name: 'tenor', label: 'Tenor (days), private', value: '45' }],
        note: 'Rate and tenor go to your bank\'s private collection; the ledger keeps only their hash.',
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

  const termsBox = h('div');
  const claimRows = claims.map(c => h('tr', {},
    h('td', {}, claimLabel(c.type), h('div', { class: 'small muted' }, c.id)),
    h('td', {}, nameOf(s, c.holder)),
    h('td', { class: 'num' }, amt({ ccy: c.amt.ccy, value: c.outstanding })),
    h('td', {}, status(c.status)),
    h('td', {}, c.termsHash ? h('button', { class: 'btn ghost', onclick: () => showTerms(termsBox, c) }, 'Who holds the terms') : '')));

  clear(side, h('div', { class: 'panel' },
    h('h2', {}, r.invoiceNo || r.id),
    h('p', { class: 'small muted' }, `${nameOf(s, r.supplier)} to ${nameOf(s, r.buyer)}, issued ${r.issueDate}, due ${r.dueDate}${r.realisationDue ? `, proceeds due by ${r.realisationDue}` : ''}`),
    h('div', { class: 'stats' }, h('div', {}, h('b', {}, amt(r.amt)), h('span', {}, 'invoice')), h('div', {}, h('b', {}, money(r.available, ccy)), h('span', {}, 'available')), h('div', {}, status(r.status))),
    capBar(r, s.claims, { big: true }),
    r.fxExposure ? h('div', {}, h('p', { class: 'small muted' }, `FX exposure: ${money(r.fxAvailable, ccy)} still unhedged`), capBar(r, s.claims, { bucket: 'fx' })) : null,
    claims.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Claim'), h('th', {}, 'Holder'), h('th', { class: 'num' }, 'Outstanding'), h('th', {}, 'Status'), h('th', {}, ''))), h('tbody', {}, claimRows))
      : h('p', { class: 'small muted' }, role('LENDER') ? 'You hold no claims on this invoice. Other lenders\' claims are not shown, only what is left.' : 'No claims.'),
    termsBox,
    h('details', {}, h('summary', { class: 'small' }, 'What the ledger holds for this invoice'),
      h('div', { class: 'mono' }, `fingerprint ${r.fingerprint}`), h('div', { class: 'mono' }, `document ${r.docDigest}`), h('div', { class: 'mono' }, `version ${r.version}, last written by ${r.updatedTx}`),
      h('button', { class: 'btn ghost', onclick: () => showDoc(side, r) }, 'Open the off-ledger document'))),
    h('h2', {}, 'What you can do'),
    acts.length ? h('div', { class: 'actions' }, acts) : h('p', { class: 'muted' }, 'Nothing for you to do on this invoice right now.'));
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
    return void clear(work, h('h1', {}, 'Capacity estimate'), h('p', { class: 'lede' }, 'Only an MSME, or a lender it has consented to, can see a capacity estimate.'));
  }
  const pick = h('select', {}, (role('SUPPLIER') ? msmes.filter(m => m.id === app.me.id) : msmes).map(m => h('option', { value: m.id }, m.name)));
  const box = h('div');
  const stress = { defaultGroup: false, noGuarantor: false, inrBps: '0', sectorShockBps: '0' };
  const tog = (k, label) => h('label', {}, h('input', { type: 'checkbox', onchange: e => { stress[k] = e.target.checked; run(); } }), label);
  const inr = h('select', { onchange: e => { stress.inrBps = e.target.value; run(); } }, [['0', 'No INR stress'], ['500', 'INR 5% stronger'], ['1000', 'INR 10% stronger']].map(([v, l]) => h('option', { value: v }, l)));
  const sec = h('select', { onchange: e => { stress.sectorShockBps = e.target.value; run(); } }, [['0', 'No sector shock'], ['1500', 'Largest sector +15% haircut']].map(([v, l]) => h('option', { value: v }, l)));
  pick.addEventListener('change', () => run());
  clear(work, h('h1', {}, navLabel('capacity')),
    h('p', { class: 'lede' }, 'An indicative estimate of how much more receivable finance the portfolio could support, under stated assumptions. Every step is a rule with a reason. No AI; the same inputs always give the same hash.'),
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

function estimateView(r, codes) {
  const scale = Math.max(...r.waterfall.map(x => Math.abs(x.amount)), 1);
  let run = 0;
  const rows = r.waterfall.map(st => {
    let left, width;
    if (st.total) { run = st.amount; left = 0; width = st.amount; }
    else if (st.amount < 0) { left = run + st.amount; width = -st.amount; run += st.amount; }
    else { left = run; width = st.amount; run += st.amount; }
    if (!st.total && st.amount === 0) return null;
    return h('div', { class: 'ln ' + (st.total ? 'tot' : st.amount < 0 ? 'neg' : 'pos') },
      h('span', { title: st.code ? codes[st.code] : '' }, st.label),
      h('div', { class: 'bar' }, h('i', { style: { left: (100 * Math.max(left, 0) / scale) + '%', width: (100 * Math.abs(width) / scale) + '%' } })),
      h('span', { class: 'amt' }, money(st.amount)));
  });
  return h('div', {},
    h('div', { class: 'grid2' },
      h('div', { class: 'panel' }, h('div', { class: 'small muted' }, 'Indicative estimate'), h('div', { class: 'est' }, money(r.estimate)), status(r.status),
        h('p', { class: 'small' }, r.disclaimer),
        h('p', { class: 'small muted' }, `Model ${r.modelVersion}, ledger block ${r.ledgerBlock}, as of ${r.asOf}`),
        h('div', { class: 'mono' }, 'inputs ' + r.inputsHash), h('div', { class: 'mono' }, 'result ' + r.resultHash)),
      h('div', { class: 'panel' }, h('b', {}, 'Needs a person to look at'),
        r.review.length ? h('ul', {}, r.review.map(x => h('li', { class: 'small' }, x.message))) : h('p', { class: 'small muted' }, 'Nothing flagged.'))),
    h('h2', {}, 'How the estimate is built'),
    h('div', { class: 'panel wf' }, rows),
    h('h2', {}, 'Reasons, largest effect first'),
    h('table', {}, h('tbody', {}, r.reasons.map(x => h('tr', {}, h('td', {}, h('span', { class: 'code' }, x.code)), h('td', {}, x.message), h('td', { class: 'num' }, x.impact ? money(x.impact) : ''))))),
    h('h2', {}, 'Invoice by invoice'),
    h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Invoice'), h('th', {}, 'Buyer group'), h('th', { class: 'num' }, 'Open (₹)'), h('th', { class: 'num' }, 'Haircut'), h('th', { class: 'num' }, 'Lendable'), h('th', {}, 'Why'))),
      h('tbody', {}, r.lines.map(l => h('tr', {}, h('td', {}, l.receivableId, h('div', { class: 'small muted' }, l.ccy)), h('td', {}, l.group),
        h('td', { class: 'num' }, money(l.openInr)), h('td', { class: 'num' }, l.excluded ? 'excluded' : (l.haircutBps / 100).toFixed(1) + '%'),
        h('td', { class: 'num' }, money(l.lendable)), h('td', { class: 'small' }, l.codes.join(', ')))))));
}

// ------------------------------------------------------------ demo

const scenarios = [
  ['A', 'Two banks, one invoice', 'A ₹9,00,000 domestic invoice. BankA and BankB reserve at the same instant; then BankB tries to take more than is left as security for a credit line.'],
  ['B', 'Same rule, export invoice', 'A US$50,000 export invoice is hedged US$40,000 at BankA; BankB tries US$30,000.'],
  ['C', 'The whole picture', 'Kavach Auto\'s capacity estimate: domestic first, then its export invoice and an INR stress test.'],
  ['D', 'Money arrives, everything releases', 'The buyer pays; one confirmation settles financing, frees guarantee cover and releases a hypothecation. A replayed reference is refused.'],
];

async function demo(work) {
  const list = h('ol', { class: 'steps' });
  const head = h('p', { class: 'muted' }, 'Each scenario runs real transactions on the network, step by step, with fresh invoices, so you can run it again.');
  const buttons = scenarios.map(([id, title, text]) => {
    const b = h('button', {}, h('b', {}, `${id}. ${title}`), h('span', { class: 'small' }, text));
    b.addEventListener('click', async () => {
      buttons.forEach(x => { x.disabled = true; });
      clear(list);
      clear(head, h('b', {}, `Running scenario ${id}: ${title}`));
      try {
        await stream('/api/demo/' + id, st => {
          if (st.done) { clear(head, h('b', {}, st.ok ? `Scenario ${id} showed everything it set out to.` : `Scenario ${id} finished, but a step did not go as expected (marked below).`)); return; }
          list.append(stepView(st));
          list.lastChild.scrollIntoView({ block: 'nearest', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
        });
      } catch (e) { clear(head, h('b', {}, e.message)); }
      buttons.forEach(x => { x.disabled = false; });
    });
    return b;
  });
  clear(work, h('h1', {}, 'Demo mode'), h('p', { class: 'lede' }, 'Four short stories, each about two minutes, each one rule enforced by four organisations\' nodes.'),
    h('div', { class: 'scen' }, buttons), head, list);
}

function stepView(st) {
  const who = st.actor ? (app.members[st.actor] || {}).short || st.actor : '';
  const body = [h('h3', {}, st.title, who ? h('span', { class: 'small muted' }, `  ${who}`) : null), h('p', {}, st.say)];
  if (st.result) body.push(outcome(st.result));
  if (st.legs) body.push(h('div', { class: 'legs' }, st.legs.map(l => h('div', {}, h('b', {}, (app.members[l.actor] || {}).short || l.actor), outcome(l)))));
  if (st.estimate) {
    const e = st.estimate;
    body.push(h('div', { class: 'outcome' }, h('div', { class: 'small muted' }, e.label), h('div', { class: 'est' }, money(e.estimate)),
      h('ul', {}, e.reasons.map(x => h('li', { class: 'small' }, h('span', { class: 'code' }, x.code), ' ', x.message, x.impact ? ` (${money(x.impact)})` : '')))));
  }
  if (!st.ok) body.push(h('p', { class: 'small' }, h('b', {}, 'Expected: '), st.expect));
  return h('li', {}, h('div', {}, body));
}

// ------------------------------------------------------------ audit

async function audit(work) {
  const box = h('div'), rej = h('div');
  clear(work, h('h1', {}, navLabel('audit')),
    h('p', { class: 'lede' }, `Every committed change, read from ${app.me.org}'s own database, newest first. Transactions that concern another lender are shown without detail.`),
    box, h('h2', {}, 'Refused and invalid attempts'), h('p', { class: 'note' }, 'The ledger records only what committed. The API keeps a log of the rest, off-ledger. These are yours.'), rej);
  const load = async () => {
    const [a, r] = await Promise.all([api(q('/api/audit?limit=80')), api(q('/api/rejections?limit=50'))]);
    clear(box, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Block'), h('th', {}, 'When'), h('th', {}, 'Function'), h('th', {}, 'What happened'), h('th', {}, 'Records'))),
      h('tbody', {}, a.entries.map(e => h('tr', {}, h('td', {}, e.block), h('td', { class: 'small' }, when(e.at)), h('td', { class: 'code' }, e.fn),
        h('td', {}, prettify(e.summary), h('div', { class: 'mono muted' }, e.txId)), h('td', { class: 'small' }, (e.changes || []).map(c => h('div', {}, `${c.action.toLowerCase()} ${c.doc} v${c.version}`))))))));
    clear(rej, r.entries.length ? h('table', {}, h('tbody', {}, r.entries.map(x => h('tr', {}, h('td', { class: 'small' }, when(x.at)), h('td', { class: 'code' }, x.fn),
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
    h('p', { class: 'lede' }, 'Four organisations, each with a Lite Peer that endorses, a Committing Peer that validates and writes, and its own YugabyteDB. Three Raft orderers put transactions in order; any two can carry on.'), box,
    h('p', { class: 'note' }, 'To see resilience: stop one orderer (docker compose stop orderer2.jaal.test), then run a demo scenario. Writes continue. Start it again with docker compose start orderer2.jaal.test.'));
  const load = async () => {
    const n = await api('/api/network');
    clear(box,
      h('div', { class: 'nodes' }, n.orgs.map(o => h('div', { class: 'panel' }, h('b', {}, o.name), h('div', { class: 'small muted' }, o.msp),
        h('div', { class: 'stats' }, h('div', {}, h('b', {}, o.height), h('span', {}, 'last block in its database'))),
        h('div', { class: 'small' }, h('span', { class: 'dot' + (o.stateDatabase === 'up' ? ' up' : '') }), 'YugabyteDB'),
        Object.entries(o.nodes).map(([addr, up]) => h('div', { class: 'small' }, h('span', { class: 'dot' + (up ? ' up' : '') }), addr.replace(/:\d+$/, '')))))),
      h('h2', {}, 'Ordering service'),
      h('div', { class: 'panel' }, Object.entries(n.orderers).map(([addr, up]) => h('div', {}, h('span', { class: 'dot' + (up ? ' up' : '') }), addr)),
        h('p', {}, `${n.raft.up} of ${n.raft.of} orderers up: ${n.raft.writesPossible ? 'writes can be ordered' : 'no majority, writes will fail'}.`)),
      h('p', { class: 'note' }, n.policy));
  };
  await load();
  every(3000, load);
}

export const pages = { overview, invoices, capacity, demo, audit, network };
