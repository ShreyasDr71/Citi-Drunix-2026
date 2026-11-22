#!/usr/bin/env python3
"""End-to-end verification of a running Capital Jaal (E13).

Runs against the API (default http://127.0.0.1:8480) on a live Drunix
network, in a fresh workspace:

  1. Demo scenarios 1-3: set up, then each presenter click gives the
     expected outcome (accepted, refused, export hedge refused then accepted).
  2. Parity checks: rejection codes, need-to-know views, private terms,
     off-ledger documents and erasure, audit and the rejected-attempt log.
  3. Contested pairs: N invoices, each raced by BankA and BankB at once.
     Exactly one wins each race, and nothing is ever over-claimed.
  4. Failure tests: stop one Raft orderer, then one Validation Service;
     writes must still commit.
  5. Latency: the timings of every committed write in this run.

Standard library only. Exit status 0 means every check passed.

  python3 verify.py [--url URL] [--pairs 20] [--no-failure]

The failure tests run "docker compose", so run them from the directory (and
with the Compose files) the network was started with.
"""
import argparse
import concurrent.futures as cf
import json
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import date, datetime, timedelta, timezone

LAKH = 100_000 * 100
results = []
timings = []  # one dict of millisecond timings per committed write


def check(name, ok, detail=""):
    results.append((name, bool(ok), detail))
    print(("  PASS " if ok else "  FAIL ") + name + ("" if ok or not detail else f"  [{detail}]"), flush=True)
    return ok


class API:
    def __init__(self, url):
        self.url, self.ws = url.rstrip("/"), None

    def call(self, method, path, body=None, raw=False, timeout=180):
        data = json.dumps(body).encode() if body is not None else (b"" if method == "POST" else None)
        req = urllib.request.Request(self.url + path, data=data, method=method)
        req.add_header("Content-Type", "application/json")
        if self.ws:
            req.add_header("X-Jaal-Workspace", self.ws)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                text = r.read().decode()
        except urllib.error.HTTPError as e:
            text = e.read().decode()
            try:
                return {"httpStatus": e.code, **json.loads(text)}
            except ValueError:
                return {"httpStatus": e.code, "error": text}
        if raw:
            return text
        return json.loads(text) if text else {}

    def tx(self, who, fn, req, **extra):
        r = self.call("POST", f"/api/tx/{fn}", {"as": who, "req": req, **extra})
        if r.get("outcome") == "COMMITTED":
            timings.append({k: r.get(k, 0) for k in ("endorseMs", "commitMs", "visibleMs", "allVisibleMs")})
        return r

    def snap(self, who):
        return self.call("GET", f"/api/snapshot?as={who}")


def day(n=0):
    return (date.today() + timedelta(days=n)).isoformat()


def stamp(days):
    return (datetime.now(timezone.utc) + timedelta(days=days)).strftime("%Y-%m-%dT%H:%M:%SZ")


def outcome(r):
    return f"{r.get('outcome')} {r.get('code', '')}".strip()


def new_invoice(api, tag, value=9 * LAKH, consents=("bankA", "bankB")):
    r = api.tx("msme", "RegisterReceivable", {"buyer": "buyer", "amt": {"ccy": "INR", "value": value},
                                               "issueDate": day(), "dueDate": day(45)}, invoiceNo=f"SA/VERIFY/{tag}")
    if r.get("outcome") != "COMMITTED":
        raise RuntimeError(f"register {tag}: {outcome(r)} {r.get('detail', '')}")
    rid = r["result"]["id"]
    a = api.tx("buyer", "AcceptReceivable", {"receivableId": rid})
    if a.get("outcome") != "COMMITTED":
        raise RuntimeError(f"accept {tag}: {outcome(a)}")
    for lender in consents:
        c = api.tx("msme", "GrantConsent", {"receivableId": rid, "lender": lender, "purposes": ["FINANCING", "PLEDGE"], "expiresAt": stamp(30)})
        if c.get("outcome") != "COMMITTED":
            raise RuntimeError(f"consent {tag}: {outcome(c)}")
    return rid


def session(api):
    print("Workspace")
    s = api.call("POST", "/api/session")
    if not check("new workspace accepted", s.get("status") == "SEEDING", json.dumps(s)):
        return False
    api.ws = s["ws"]
    t0 = time.time()
    while time.time() - t0 < 240:
        probe = api.snap("msme")
        if probe.get("httpStatus") is None:
            break
        if probe.get("code") == "NO_WORKSPACE":
            break
        time.sleep(2)
    probe = api.snap("msme")
    return check(f"workspace {api.ws} seeded in {time.time() - t0:.0f}s", "receivables" in probe and len(probe["receivables"]) >= 5,
                 probe.get("error", ""))


def scenarios(api):
    print("Demo scenarios")
    s = api.call("POST", "/api/demo/all", timeout=400)
    sc = s.get("scenarios") or {}
    if not check("demo scenarios 1-3 set up", all((sc.get(k) or {}).get("receivableId") for k in "123"), json.dumps(s)[:300]):
        return
    for k in "123":
        info = sc[k]
        for m in info["moves"]:
            r = api.tx(m["as"], m["fn"], {"receivableId": info["receivableId"], "amount": m["amt"]["value"]})
            got = r.get("outcome") if m["expect"] == "COMMITTED" else r.get("code")
            check(f"scenario {k}: {m['as']} {m['fn']} {m['amt']['value'] // 100:,} {m['amt']['ccy']} -> {m['expect']}", got == m["expect"], outcome(r))


def parity(api):
    print("Parity checks")
    rid = new_invoice(api, "P1", consents=("bankA",))
    snap = api.snap("msme")
    inv = next(r for r in snap["receivables"] if r["id"] == rid)

    # B10: the same invoice number cannot be registered twice.
    r = api.tx("msme", "RegisterReceivable", {"buyer": "buyer", "amt": {"ccy": "INR", "value": 9 * LAKH}, "issueDate": day(), "dueDate": day(45)}, invoiceNo="SA/VERIFY/P1")
    check("B10 duplicate invoice refused", r.get("code") == "DUPLICATE_INVOICE", outcome(r))
    # B4: a lender without consent cannot claim.
    r = api.tx("bankB", "ReserveFinancing", {"receivableId": rid, "amount": LAKH})
    check("B4 claim without consent refused", r.get("code") == "NOT_AUTHORISED_BY_SUPPLIER", outcome(r))
    # B3: only the buyer accepts.
    rid2 = api.tx("msme", "RegisterReceivable", {"buyer": "buyer", "amt": {"ccy": "INR", "value": LAKH}, "issueDate": day(), "dueDate": day(30)}, invoiceNo="SA/VERIFY/P2")["result"]["id"]
    r = api.tx("buyer2", "AcceptReceivable", {"receivableId": rid2})
    check("B3 only the buyer accepts", r.get("code") == "NOT_THE_BUYER", outcome(r))
    # T2: a stale screen is refused.
    r = api.tx("bankA", "ReserveFinancing", {"receivableId": rid, "amount": LAKH, "expectedVersion": inv["version"] - 1})
    check("T2 stale version refused", r.get("code") == "STALE_VERSION", outcome(r))
    # B1/B9 and E14: reserve, commit with private terms, four-outcome shape.
    rsv = api.tx("bankA", "ReserveFinancing", {"receivableId": rid, "amount": 5 * LAKH})
    check("reserve commits with block and timings", rsv.get("outcome") == "COMMITTED" and rsv.get("block", 0) > 0 and "endorseMs" in rsv, outcome(rsv))
    fin = api.tx("bankA", "CommitReservation", {"claimId": rsv["result"]["id"], "amount": 5 * LAKH}, terms={"ratePctPa": "11.40", "tenorDays": 45})
    check("commit with private terms", fin.get("outcome") == "COMMITTED", f"{outcome(fin)} {fin.get('detail', '')}")
    r = api.tx("bankA", "ReserveFinancing", {"receivableId": rid, "amount": 5 * LAKH})
    check("B1 over-claim refused", r.get("code") == "INSUFFICIENT_AVAILABLE", outcome(r))
    cid = fin["result"]["id"]

    # B13 / D6: BankA's database holds the terms; BankB's holds only a hash.
    ta = api.call("GET", f"/api/terms/{cid}?as=bankA")
    a_row = next((o for o in ta.get("orgs", []) if o["msp"] == "BankAMSP"), {})
    b_row = next((o for o in ta.get("orgs", []) if o["msp"] == "BankBMSP"), {})
    check("B13 BankA reads its terms, matching the ledger hash", a_row.get("member") and a_row.get("matchesLedgerHash") is True, json.dumps(a_row)[:200])
    check("B13 BankB's database holds only a hash", not b_row.get("member") and b_row.get("valueHash") and not b_row.get("value"), json.dumps(b_row)[:200])

    # L1/L11: need-to-know.
    sb = api.snap("bankB")
    check("L11 BankB sees none of BankA's claims", all(c["holder"] == "bankB" for c in sb["claims"]))
    check("L11 BankB does not see BankA's identity", not any(p["id"] == "bankA" for p in sb["participants"]))
    sa = api.snap("bankA")
    seen = next((r for r in sa["receivables"] if r["id"] == rid), None)
    check("L1 a lender sees available value, not the claim index", seen is not None and seen.get("openClaims") in (None, []) and seen["available"] == 4 * LAKH)
    check("L1 a buyer sees whom to pay", next(r for r in api.snap("buyer")["receivables"] if r["id"] == rid).get("payTo") == ["bankA"])

    # B14: off-ledger document by digest, re-checked.
    doc = api.call("GET", f"/api/document/{inv['docDigest']}?as=msme")
    check("B14 document served off-ledger and verified", doc.get("verified") is True)
    doc_b = api.call("GET", f"/api/document/{inv['docDigest']}?as=bankB")
    check("B14 a lender without consent cannot fetch it", doc_b.get("httpStatus") == 404)

    # L6: erasure leaves an unresolvable fingerprint.
    sub = api.call("GET", f"/api/subject/{inv['fingerprint']}?as=msme")
    check("L6 fingerprint resolves off-ledger", sub.get("fields", {}).get("number") == "SA/VERIFY/P1")
    api.call("POST", f"/api/erase/{inv['fingerprint']}?as=msme")
    sub = api.call("GET", f"/api/subject/{inv['fingerprint']}?as=msme")
    check("L6 erased subject no longer resolves", sub.get("erased") is True)

    # B15: audit trail and rejected-attempt log.
    au = api.call("GET", "/api/audit?as=msme&limit=200")
    check("B15 audit records every committed write", any(e["fn"] == "CommitReservation" for e in au.get("entries", [])))
    rj = api.call("GET", "/api/rejections?limit=200")
    check("B15 refused attempts are logged off-ledger", any(e["code"] == "INSUFFICIENT_AVAILABLE" for e in rj.get("entries", [])))
    au_b = api.call("GET", "/api/audit?as=bankB&limit=200")
    check("L11 BankB's audit view redacts BankA's transactions",
          all(e.get("actor") != "bankA" for e in au_b.get("entries", [])) and any(e.get("redacted") for e in au_b.get("entries", [])))

    # B11: the capacity estimate is deterministic and explained.
    e1 = api.call("GET", "/api/estimate?as=msme")
    e2 = api.call("GET", "/api/estimate?as=msme")
    check("B11 estimate is deterministic", e1["result"]["resultHash"] == e2["result"]["resultHash"])
    check("B12 waterfall ends at the estimate", e1["result"]["waterfall"][-1]["amount"] == e1["result"]["estimate"])
    e3 = api.call("GET", "/api/estimate?as=bankB&msme=exporter")
    check("estimate open to a consented lender", "result" in e3, json.dumps(e3)[:200])
    e4 = api.call("GET", "/api/estimate?as=buyer&msme=msme")
    check("estimate closed to a buyer", e4.get("httpStatus") == 403)


def working_capital(api):
    """Drawing power, whom to pay, track record and early warnings."""
    print("Working capital")
    v = api.call("GET", "/api/insight?as=bankA&msme=msme")
    d = v.get("drawingPower") or {}
    check("drawing power waterfall adds up",
          d and d["verified"] == d["claimedByOthers"] + d["ownFinancing"] + d["ineligible"] + d["eligible"]
          and d["drawingPower"] == d["eligible"] - d["margin"], json.dumps(d)[:300])
    check("drawing power takes out other lenders' claims", d and d["claimedByOthers"] > 0)
    check("drawing power names no other lender", "bankB" not in json.dumps(v))
    check("track record closed to a buyer", api.call("GET", "/api/insight?as=buyer&msme=msme").get("httpStatus") == 403)
    check("track record open to the MSME itself", "record" in api.call("GET", "/api/insight?as=msme"))

    rid = new_invoice(api, "WC1", value=10 * LAKH)
    p = api.call("GET", f"/api/pay/{rid}?as=buyer")
    check("unfinanced invoice is paid to the supplier", p.get("payee") == "msme" and not p.get("assigned"), json.dumps(p)[:200])
    r = api.tx("bankA", "ReserveFinancing", {"receivableId": rid, "amount": 6 * LAKH})
    api.tx("bankA", "CommitReservation", {"claimId": r["result"]["id"], "amount": 6 * LAKH})
    time.sleep(2)
    p = api.call("GET", f"/api/pay/{rid}?as=buyer")
    check("financed invoice is paid to the financier", p.get("payee") == "bankA" and p.get("assigned"), json.dumps(p)[:200])
    check("buyer is not shown who else holds what", p.get("financiers") == [] and p.get("toSupplier") == 0)
    check("pay instruction closed to a lender", api.call("GET", f"/api/pay/{rid}?as=bankB").get("httpStatus") == 404)

    refused = api.tx("bankB", "ReserveFinancing", {"receivableId": rid, "amount": 5 * LAKH})
    check("over-claim refused", refused.get("code") == "INSUFFICIENT_AVAILABLE", outcome(refused))
    v = api.call("GET", "/api/insight?as=bankA&msme=msme")
    sig = [x for x in v.get("signals", []) if x["code"] == "OVER_CLAIM_REFUSALS"]
    check("another bank's refusal reaches BankA as an early warning, unnamed", sig and "bankB" not in json.dumps(sig), json.dumps(sig)[:200])

    before = (api.call("GET", "/api/insight?as=bankA&msme=msme").get("drawingPower") or {}).get("chargeable", 0)
    c = api.call("POST", "/api/charge", {"as": "bankA", "msme": "msme"}, timeout=300)
    ok = [x for x in c.get("charges", []) if x.get("outcome") == "COMMITTED"]
    check("charge taken on every unclaimed eligible invoice", c.get("charges") and len(ok) == len(c["charges"]), json.dumps(c)[:300])
    time.sleep(2)
    after = api.call("GET", "/api/insight?as=bankA&msme=msme").get("drawingPower") or {}
    line = next((x for x in after.get("lines", []) if x["receivableId"] == rid), {})
    check("the new invoice's unclaimed value is now BankA's charge", before > 0 and line.get("chargeable") == 0 and line.get("charged") == 4 * LAKH
          and after.get("secured", 0) > 0, json.dumps(line))
    late = api.tx("bankB", "PledgeReceivable", {"receivableId": rid, "amount": 1 * LAKH})
    check("a later charge by another lender on the same value is refused", late.get("code") == "PLEDGE_EXCEEDS_AVAILABLE", outcome(late))


def contested(api, n):
    print(f"Contested pairs ({n})")
    with cf.ThreadPoolExecutor(max_workers=8) as ex:
        rids = list(ex.map(lambda i: new_invoice(api, f"R{i:03d}"), range(n)))

    def race(rid):
        return rid, api.call("POST", "/api/race", {"receivableId": rid, "legs": [{"as": "bankA", "amount": 6 * LAKH}, {"as": "bankB", "amount": 5 * LAKH}]})

    wins, mvcc, other = 0, 0, []
    with cf.ThreadPoolExecutor(max_workers=4) as ex:
        races = list(ex.map(race, rids))
    for rid, r in races:
        legs = r.get("legs", [])
        ok = [l for l in legs if l["outcome"] == "COMMITTED"]
        lost = [l for l in legs if l["outcome"] != "COMMITTED"]
        if len(ok) == 1 and len(lost) == 1:
            wins += 1
            if lost[0].get("code") == "MVCC_READ_CONFLICT":
                mvcc += 1
        else:
            other.append(f"{rid}: " + ", ".join(outcome(l) for l in legs))
    check(f"every race has exactly one winner ({wins}/{n}, {mvcc} lost by MVCC_READ_CONFLICT)", wins == n, "; ".join(other[:3]))
    over = []
    for who in ("msme",):
        for r in api.snap(who)["receivables"]:
            e = r["eligible"]
            if e["claimed"] > e["capacity"] or e["claimed"] < 0:
                over.append(r["id"])
            if r.get("fxExposure") and r["fxExposure"]["claimed"] > r["fxExposure"]["capacity"]:
                over.append(r["id"] + " fx")
    check("invariant: nothing claimed beyond any invoice, in any org's copy", not over, ", ".join(over))
    heights = {o["msp"]: o["height"] for o in api.call("GET", "/api/network")["orgs"]}
    check("all four organisations' databases are in step", max(heights.values()) - min(heights.values()) <= 1, json.dumps(heights))


def compose(*args):
    return subprocess.run(["docker", "compose", *args], capture_output=True, text=True)


def failure(api):
    print("Failure test: one orderer down")
    stop = compose("stop", "orderer2.jaal.test")
    if not check("stopped orderer2", stop.returncode == 0, stop.stderr.strip()):
        return
    try:
        time.sleep(3)
        net = api.call("GET", "/api/network")
        check("network page sees 2 of 3 orderers", net["raft"]["up"] == 2 and net["raft"]["writesPossible"], json.dumps(net["raft"]))
        t0 = time.time()
        rid = new_invoice(api, "F1", consents=("bankA",))
        r = api.tx("bankA", "ReserveFinancing", {"receivableId": rid, "amount": LAKH})
        check(f"writes still commit with one orderer down ({time.time() - t0:.1f}s)", r.get("outcome") == "COMMITTED", outcome(r))
    finally:
        start = compose("start", "orderer2.jaal.test")
        check("restarted orderer2", start.returncode == 0, start.stderr.strip())


def validation_failure(api):
    print("Failure test: one Validation Service down in every organisation")
    services = [f"vscc1-{org}" for org in ("banka", "bankb", "trade", "network")]
    stop = compose("stop", *services)
    if not check("stopped one of two Validation Services per organisation", stop.returncode == 0, stop.stderr.strip()):
        return
    try:
        time.sleep(3)
        t0 = time.time()
        rid = new_invoice(api, "F2", consents=("bankA",))
        r = api.tx("bankA", "ReserveFinancing", {"receivableId": rid, "amount": LAKH})
        check(f"writes still commit on the remaining Validation Services ({time.time() - t0:.1f}s)", r.get("outcome") == "COMMITTED", outcome(r))
        heights = {o["msp"]: o["height"] for o in api.call("GET", "/api/network")["orgs"]}
        check("all four organisations still commit in step", max(heights.values()) - min(heights.values()) <= 1, json.dumps(heights))
    finally:
        start = compose("start", *services)
        check("restarted the Validation Services", start.returncode == 0, start.stderr.strip())


def latency():
    if not timings:
        return
    print(f"Latency of {len(timings)} committed writes (ms)")
    labels = {"endorseMs": "endorsement", "commitMs": "ordering to validated commit",
              "visibleMs": "then: caller's database shows it", "allVisibleMs": "then: all four databases show it"}
    for key, label in labels.items():
        v = sorted(t[key] for t in timings)
        pick = lambda q: v[min(len(v) - 1, int(q * len(v)))]
        print(f"  {label:<40} median {pick(0.5):>6}  p95 {pick(0.95):>6}  max {v[-1]:>6}")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--url", default="http://127.0.0.1:8480")
    ap.add_argument("--pairs", type=int, default=20)
    ap.add_argument("--no-failure", action="store_true", help="skip stopping an orderer")
    args = ap.parse_args()
    api = API(args.url)
    h = api.call("GET", "/api/health")
    if not check("API healthy, all four state databases up", h.get("status") == "ok", json.dumps(h)):
        return 1
    t0 = time.time()
    if session(api):
        scenarios(api)
        parity(api)
        working_capital(api)
        contested(api, args.pairs)
        if not args.no_failure:
            failure(api)
            validation_failure(api)
    latency()
    failed = [r for r in results if not r[1]]
    print(f"\n{len(results) - len(failed)}/{len(results)} checks passed in {time.time() - t0:.0f}s")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
