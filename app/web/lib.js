// Small helpers shared by every page: DOM building (text only, never HTML
// strings from data), API calls and money formatting.

export function h(tag, attrs = {}, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k === 'style') Object.assign(el.style, v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid === undefined || kid === null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

export function clear(el, ...kids) { el.replaceChildren(...kids.flat(Infinity).filter(Boolean)); return el; }

export async function api(path, opts = {}) {
  const init = { method: opts.method || 'GET', headers: {}, credentials: 'same-origin' };
  if (opts.body !== undefined) {
    init.method = opts.method || 'POST';
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(opts.body);
  }
  const res = await fetch(path, init);
  const text = await res.text();
  let data;
  try { data = text ? JSON.parse(text) : {}; } catch { data = { error: text }; }
  if (!res.ok) {
    const err = new Error(data.error || res.statusText);
    err.code = data.code; err.status = res.status;
    throw err;
  }
  return data;
}

// stream reads an NDJSON response, calling onLine for each object.
export async function stream(path, onLine) {
  const res = await fetch(path, { method: 'POST', credentials: 'same-origin' });
  if (!res.ok) {
    let msg = res.statusText;
    try { msg = (await res.json()).error || msg; } catch { /* keep status text */ }
    throw new Error(msg);
  }
  const reader = res.body.getReader();
  const dec = new TextDecoder();
  let buf = '';
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buf += dec.decode(value, { stream: true });
    let i;
    while ((i = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, i).trim();
      buf = buf.slice(i + 1);
      if (line) onLine(JSON.parse(line));
    }
  }
}

// Indian digit grouping: 12,34,567.
function group(n) {
  const s = String(n);
  if (s.length <= 3) return s;
  let head = s.slice(0, -3), out = ',' + s.slice(-3);
  while (head.length > 2) { out = ',' + head.slice(-2) + out; head = head.slice(0, -2); }
  return head + out;
}

export function money(minor, ccy = 'INR') {
  const neg = minor < 0;
  const v = Math.abs(Math.trunc(minor));
  const major = Math.trunc(v / 100), paise = v % 100;
  const body = (ccy === 'INR' ? '₹' + group(major) : 'US$' + major.toLocaleString('en-US')) + (paise ? '.' + String(paise).padStart(2, '0') : '');
  return (neg ? '−' : '') + body;
}

export const amt = a => a ? money(a.value, a.ccy) : '';

export function toMinor(text) {
  const n = Number(String(text).replace(/[,\s₹$]/g, ''));
  return Number.isFinite(n) ? Math.round(n * 100) : NaN;
}

export function when(s) {
  if (!s) return '';
  const d = new Date(s);
  return isNaN(d) ? s : d.toLocaleString('en-IN', { dateStyle: 'medium', timeStyle: 'short' });
}

export function today(offset = 0) {
  const d = new Date(Date.now() + offset * 864e5);
  return d.toISOString().slice(0, 10);
}

export function store(key, value) {
  try {
    if (value === undefined) return localStorage.getItem(key);
    if (value === null) localStorage.removeItem(key); else localStorage.setItem(key, value);
  } catch { /* storage may be unavailable; the app works without it */ }
  return null;
}

export function status(s) { return h('span', { class: 'status s-' + s }, s); }

// prettify turns ledger summaries' raw minor units ("INR 30000000") into money.
export function prettify(text) {
  return String(text || '').replace(/(INR|USD) (\d+)/g, (_, c, v) => money(Number(v), c));
}
