// Reusable pieces: the capacity bar, outcome stamps, and action forms.
import { h, money, api, toMinor, prettify } from './lib.js';

const kinds = { FINANCING: 'fin', PLEDGE: 'plg', HEDGE: 'hdg' };

// claimLabel is how a claim type reads in the UI. A PLEDGE claim models a
// charge over the receivable by hypothecation: receivables are actionable
// claims, not goods, so they cannot be pledged in the Contract Act sense.
const claimLabels = { FINANCING: 'financing', PLEDGE: 'hypothecation', HEDGE: 'hedge', COVER: 'cover' };
export const claimLabel = t => claimLabels[t] || String(t).toLowerCase();

// capBar draws an invoice's eligible value and what is claimed on it.
// Segments the viewer cannot see (another lender's) are hatched.
export function capBar(r, claims, { big = false, bucket = 'eligible' } = {}) {
  const b = bucket === 'fx' ? r.fxExposure : r.eligible;
  const cap = b ? b.capacity : 0;
  const bar = h('div', { class: 'cap' + (big ? ' big' : ''), role: 'img' });
  if (!cap) return bar;
  let seen = 0;
  const mine = claims.filter(c => c.receivableId === r.id && (c.status === 'ACTIVE' || c.status === 'RESERVED') &&
    (bucket === 'fx' ? c.type === 'HEDGE' : (c.type === 'FINANCING' || c.type === 'PLEDGE')));
  for (const c of mine) {
    const cls = c.status === 'RESERVED' ? 'rsv' : kinds[c.type];
    bar.append(h('i', { class: cls, style: { width: (100 * c.outstanding / cap) + '%' }, title: `${claimLabel(c.type)} ${c.status} ${money(c.outstanding, r.amt.ccy)} · ${c.holder}` }));
    seen += c.outstanding;
  }
  const claimed = b.claimed;
  if (claimed > seen) bar.append(h('i', { class: 'oth', style: { width: (100 * (claimed - seen) / cap) + '%' }, title: 'Claimed by others: details not shared' }));
  bar.setAttribute('aria-label', `${money(claimed, r.amt.ccy)} of ${money(cap, r.amt.ccy)} claimed; ${money(cap - claimed, r.amt.ccy)} available`);
  return bar;
}

export function legend() {
  return h('div', { class: 'legend' },
    h('span', {}, h('i', { style: { background: 'var(--seg-fin)' } }), 'Financed'),
    h('span', {}, h('i', { style: { background: 'var(--seg-rsv)' } }), 'Reserved'),
    h('span', {}, h('i', { style: { background: 'var(--seg-plg)' } }), 'Hypothecated'),
    h('span', {}, h('i', { style: { background: 'var(--seg-hdg)' } }), 'Hedged'),
    h('span', {}, h('i', { style: { background: '#a3afb9' } }), 'Claimed by others (not shared)'),
    h('span', {}, h('i', { style: { background: 'var(--card)', border: '1px solid var(--rule-2)' } }), 'Available'));
}

// outcome renders one write's result: the stamp, the code and its reason,
// the block and the timings.
export function outcome(res) {
  if (!res) return null;
  const parts = [h('span', { class: 'stamp ' + res.outcome }, res.outcome)];
  if (res.code) parts.push(' ', h('span', { class: 'code' }, res.code));
  const box = h('div', { class: 'outcome' }, h('div', {}, parts));
  if (res.reason) box.append(h('p', { class: 'small' }, res.reason));
  if (res.detail) box.append(h('p', { class: 'small muted' }, prettify(res.detail)));
  const t = [];
  if (res.block) t.push(`block ${res.block}`);
  if (res.endorseMs) t.push(`endorsed in ${res.endorseMs} ms`);
  if (res.commitMs) t.push(`ordered and validated in ${res.commitMs} ms`);
  if (res.outcome === 'COMMITTED') t.push(`visible in ${res.actorMsp || 'own'} database after ${res.visibleMs} ms, in all four after ${res.allVisibleMs} ms`);
  if (res.outcome === 'REJECTED') t.push('refused at endorsement: nothing was ordered or written');
  if (res.outcome === 'INVALID') t.push('ordered, then marked invalid at validation: nothing was written');
  if (t.length) box.append(h('div', { class: 'timing' }, t.join('; ')));
  if (res.offLedger) {
    const ol = Object.entries(res.offLedger).map(([k, v]) => h('div', { class: 'mono' }, `${k}: ${v}`));
    box.append(h('details', {}, h('summary', { class: 'small' }, 'Prepared off-ledger by the API'), ol));
  }
  return box;
}

// A field spec: { name, label, type: text|money|date|select|checks|hidden, options, value }
function field(f, ccy) {
  if (f.type === 'hidden') return h('input', { type: 'hidden', name: f.name, value: f.value });
  if (f.type === 'select') {
    return h('label', {}, f.label, h('select', { name: f.name },
      f.options.map(o => h('option', { value: o.value ?? o, selected: (o.value ?? o) === f.value }, o.label ?? o))));
  }
  if (f.type === 'checks') {
    return h('div', {}, h('div', { class: 'small muted' }, f.label), h('div', { class: 'checks' },
      f.options.map(o => h('label', {}, h('input', { type: 'checkbox', name: f.name, value: o, checked: (f.value || []).includes(o) }), claimLabel(o)))));
  }
  const label = f.type === 'money' ? `${f.label} (${ccy === 'INR' ? '₹' : 'US$'})` : f.label;
  return h('label', {}, label, h('input', { name: f.name, type: f.type === 'date' ? 'date' : 'text', value: f.value ?? '', inputmode: f.type === 'money' ? 'decimal' : undefined, required: f.optional ? undefined : true }));
}

// actionForm builds a collapsible form that submits a write and shows the
// outcome under it. build(values) returns the /api/tx body.
export function actionForm({ title, fn, fields, ccy = 'INR', build, onDone, open = false, note, danger = false }) {
  const out = h('div');
  const btn = h('button', { class: 'btn' + (danger ? ' danger' : ''), type: 'submit' }, title);
  const form = h('form', {}, note ? h('p', { class: 'small muted' }, note) : null, fields.map(f => field(f, ccy)), h('div', {}, btn), out);
  form.addEventListener('submit', async e => {
    e.preventDefault();
    const fd = new FormData(form);
    const v = {};
    for (const f of fields) {
      if (f.type === 'checks') v[f.name] = fd.getAll(f.name);
      else if (f.type === 'money') v[f.name] = toMinor(fd.get(f.name));
      else v[f.name] = fd.get(f.name);
    }
    btn.disabled = true; btn.textContent = 'Sending to the network…';
    try {
      const res = await api('/api/tx/' + fn, { body: build(v) });
      out.replaceChildren(outcome(res));
      if (res.outcome === 'COMMITTED' && onDone) onDone(res);
    } catch (err) {
      out.replaceChildren(h('p', { class: 'small' }, err.message));
    } finally {
      btn.disabled = false; btn.textContent = title;
    }
  });
  return h('details', { class: 'act' + (danger ? ' undo' : ''), open }, h('summary', {}, title), form);
}
