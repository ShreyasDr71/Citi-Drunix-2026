# Capital Jaal

*Jaal* means net. Capital Jaal is a shared network on [Drunix](https://github.com/npci/drunix) that enforces one rule across every institution claiming value from an Indian MSME's receivables:

> **Everything claimed against a thing can never exceed the thing.**

The main case is a **domestic** GST invoice to an Indian buyer. Today the same invoice can be:

- financed by two lenders;
- financed by one lender and pledged as collateral to another;
- covered twice by the same guarantee.

The only safeguard before money moves is the seller's declaration. Capital Jaal turns that declaration into a rule enforced by the banks' own Drunix nodes. Foreign-currency invoices add one more claim type under the same rule: FX hedges, checked across all banks.

## Status

The network, the chaincode, the API and the UI run end to end; `verify.py` proves it on the live network.

- **`docker-compose.yml`:** an unmodified Drunix v1.0.0 network with 29 containers, plus the chaincode service and the app:
  - 3 Raft orderers;
  - 4 organisations, each with a Lite Peer, a Committing Peer, 2 Validation Services, KeyDB and YugabyteDB;
  - the app, the only service published, on `127.0.0.1:8480`.
- **`chaincode/`:**
  - `contract`: the business chaincode:
    - participants and roles bound to organisations;
    - the invoice lifecycle, and the MSME's purpose-bound consent;
    - financing reservations (expiry, limits, partial commit), and reduction, release and transfer by the holder only;
    - pledges of an invoice as collateral, drawing on the same value as financing;
    - guarantees, with cover that can't be drawn twice or beyond its ratio, and that moves with a transferred claim only if the guarantee allows it;
    - two-sided payment evidence (reported by the buyer, confirmed by the payee, each reference used once, owed to the current holder), whose confirmation closes every claim and its cover in one transaction;
    - foreign-currency invoices: reference rates attested on the ledger (refused when stale), FX hedges that across all banks can never exceed the invoice's exposure, an export realisation deadline, and hedges closed by the realised proceeds;
    - private loan and hedge terms, and an audit record on every write, in every org's own database;
    - a randomized test that checks the invariant after every commit, for every claim type, including cross-org races;
  - `rules`: the core invariant;
  - `model`: one data model under every claim type (financing, pledge, hedge, guarantee cover);
  - `codes`: every rejection code, each with a plain-language reason;
  - `memledger`: an in-memory ledger with Drunix's commit behaviour (MVCC conflicts, no read-your-writes, JSON-only state, private collections) for unit tests;
  - `ledger`: a guard that only JSON reaches Drunix's SQL state;
  - `policy`: key-level policy building (not enforced by Drunix v1.0.0; see the notes).
- **`app/`:** one process, one gateway connection per organisation:
  - `fabric`: every participant signs with its own org's identity; every write ends `COMMITTED`, `REJECTED`, `INVALID` or `FAILED`, with its code, block and timings, and returns only once every org's database shows it;
  - `state`: reads are SQL on the viewing organisation's own YugabyteDB, so only committed data is shown;
  - `offledger`: names, GSTINs, invoice documents and payment references stay off the ledger, which holds keyed fingerprints and digests; erasure is supported; refused attempts are logged;
  - `risk`: the capacity estimate, an indicative, rules-based, explained estimate (no AI) with stress tests, foreign-currency haircuts, hedge offsets and the MSMED 45-day flag;
  - `api`: per-visitor workspaces seeded with fictional participants, need-to-know views, the cross-org race, and Demo Mode;
  - `web`: the UI, plain HTML, CSS and JavaScript modules embedded in the binary.
- **`verify.py`:** the four demo scenarios, parity checks, contested cross-org pairs and an orderer-down failure test, against the running network.
- **[`docs/DRUNIX-NOTES.md`](docs/DRUNIX-NOTES.md):** what we measured on Drunix, including memory and latency.

## Run it

```sh
make up      # start everything (needs Docker; about 3.6 GiB of memory), then open http://127.0.0.1:8480
make smoke   # prove the network: 3-of-4 commits, policy rejection, private data, JSON guard
make verify  # end to end: scenarios A-D, parity, 20 contested pairs, one orderer down
make test    # unit tests (Go 1.24+)
make reset   # wipe everything
```

After changing the chaincode, re-vendor it into the app: `cd app && go mod vendor`.

Everything in the demo is fictional: the companies, people, GSTINs and LEIs (built so they can't be valid), invoices and payments. The capacity estimate is indicative and uncalibrated, not a credit decision or an offer of finance.

## Licence

[Apache-2.0](LICENSE), matching Drunix.
