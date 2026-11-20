// Reusable pieces: the capacity bar, outcome stamps, action forms and AI
// explanations.
import { h, money, api, toMinor } from './lib.js';
import { app } from './app.js';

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
    h('span', {}, h('i', { style: { background: '#a3afb9' } }), 'Others'),
    h('span', {}, h('i', { style: { background: 'var(--card)', border: '1px solid var(--rule-2)' } }), 'Available'));
}

// outcome renders one write's result: the stamp, the code and its reason,
// and for a commit, its block and how long it took. A refusal can be
// explained on request; sent is the request that was refused.
const verdicts = { COMMITTED: 'Accepted', REJECTED: 'Refused', INVALID: 'Invalid' };
export function outcome(res, sent) {
  if (!res) return null;
  const parts = [h('span', { class: 'stamp ' + res.outcome, title: res.outcome }, verdicts[res.outcome] || res.outcome)];
  if (res.code) parts.push(' ', h('span', { class: 'code' }, res.code));
  const box = h('div', { class: 'outcome' }, h('div', {}, parts));
  if (res.reason) box.append(h('p', { class: 'small' }, res.reason));
  if (res.outcome === 'REJECTED' && res.code && sent && aiOn()) box.append(explainRefusal(res, sent));
  if (res.outcome === 'COMMITTED' && res.block) {
    const ms = (res.endorseMs || 0) + (res.commitMs || 0);
    box.append(h('div', { class: 'timing' }, `Block ${res.block}, ${(ms / 1000).toFixed(1)} s`));
  }
  return box;
}

// flash keeps a committed write's outcome across the page refresh that
// follows it, so "Accepted" stays on screen. It is shown once, and only
// for a few seconds after the write.
let flash = null;
export function takeFlash() {
  const f = flash;
  flash = null;
  return f && Date.now() - f.at < 15000 ? f.res : null;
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
      const sent = build(v);
      const res = await api('/api/tx/' + fn, { body: sent });
      out.replaceChildren(outcome(res, sent));
      if (res.outcome === 'COMMITTED' && onDone) { flash = { res, at: Date.now() }; onDone(res); }
    } catch (err) {
      out.replaceChildren(h('p', { class: 'small' }, err.message));
    } finally {
      btn.disabled = false; btn.textContent = title;
    }
  });
  return h('details', { class: 'act' + (danger ? ' undo' : ''), open }, h('summary', {}, title), form);
}

// ------------------------------------------------------------ AI explanations
// Advisory only: the ledger's rules decide; these put the decision into
// words. The server builds the model's facts from the signed-in
// participant's own view and checks every figure in the reply against them.

export const aiOn = () => Boolean(app.ai && app.ai.enabled);

// aiAnswer shows one explanation: its points, where it came from, and the
// exact facts the model was given.
export function aiAnswer(r) {
  return h('div', { class: 'ai' },
    h('ul', { class: 'ai-points' }, r.points.map(p => h('li', {}, p))),
    h('p', { class: 'ai-foot' }, `Written by AI (${r.model}) from what you can see${r.cached ? '; saved from an earlier request with the same figures' : ''}. Every figure was checked against the ledger. Information, not a credit decision.`),
    h('details', {}, h('summary', { class: 'small' }, 'What the AI was given'), h('pre', { class: 'mono ai-facts' }, r.facts)));
}

// askAI runs one explanation from a button: progress on the button, and the
// answer (or the error) in box. It returns whether it succeeded.
export async function askAI(btn, box, path, body) {
  const label = btn.lastChild.textContent;
  btn.disabled = true; btn.lastChild.textContent = ' Writing…';
  try {
    box.replaceChildren(aiAnswer(await api(path, { body })));
    btn.lastChild.textContent = label;
    return true;
  } catch (err) {
    box.replaceChildren(h('p', { class: 'small ai-err' }, err.message));
    btn.lastChild.textContent = ' Try again';
    return false;
  } finally {
    btn.disabled = false;
  }
}

// aiButton is a ghost button marked with the AI tag.
export const aiButton = label => h('button', { class: 'btn ghost ai-btn', type: 'button' }, h('span', { class: 'ai-tag' }, 'AI'), ' ' + label);

// explainRefusal sits inside a refused outcome, under the code's reason.
function explainRefusal(res, sent) {
  const req = sent.req || {};
  const box = h('div');
  const btn = aiButton('Explain this refusal');
  btn.addEventListener('click', async () => {
    const ok = await askAI(btn, box, `/api/ai/refusal?as=${encodeURIComponent(sent.as)}`, {
      fn: res.fn, code: res.code, receivableId: req.receivableId || '', claimId: req.claimId || '',
      amount: Number.isFinite(req.amount) ? req.amount : 0,
    });
    if (ok) btn.remove();
  });
  return h('div', { class: 'ai-slot' }, btn, box);
}
