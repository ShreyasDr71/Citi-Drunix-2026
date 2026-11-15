# Capital Jaal

*Jaal* means net. Capital Jaal is a shared network on [Drunix](https://github.com/npci/drunix) that enforces one rule across every institution claiming value from an Indian MSME's receivables:

> **Everything claimed against a thing can never exceed the thing.**

The main case is a **domestic** GST invoice to an Indian buyer. Today the same invoice can be:

- financed by two lenders;
- financed by one lender and pledged as collateral to another;
- covered twice by the same guarantee.

The only safeguard before money moves is the seller's declaration. Capital Jaal turns that declaration into a rule enforced by the banks' own Drunix nodes. Foreign-currency invoices add one more claim type under the same rule: FX hedges, checked across all banks.

## Status

The network runs; the business chaincode, API and UI come next.

- **`docker-compose.yml`:** an unmodified Drunix v1.0.0 network with 29 containers:
  - 3 Raft orderers;
  - 4 organisations, each with a Lite Peer, a Committing Peer, 2 Validation Services, KeyDB and YugabyteDB.
- **`chaincode/`:**
  - `contract`: the business chaincode so far:
    - participants and roles bound to organisations;
    - the invoice lifecycle, and the MSME's purpose-bound consent;
    - financing reservations (expiry, limits, partial commit), and reduction, release and transfer by the holder only;
    - guarantees, with cover that can't be drawn twice or beyond its ratio, and that moves with a transferred claim only if the guarantee allows it;
    - two-sided payment evidence (reported by the buyer, confirmed by the payee, each reference used once, owed to the current holder), whose confirmation closes every claim and its cover in one transaction;
    - private loan terms, and an audit event on every write;
    - a randomized test that checks the invariant after every commit, including cross-org races;
  - `rules`: the core invariant;
  - `model`: one data model under every claim type (financing, pledge, hedge, guarantee cover);
  - `codes`: every rejection code, each with a plain-language reason;
  - `memledger`: an in-memory ledger with Drunix's commit behaviour (MVCC conflicts, no read-your-writes, JSON-only state, private collections) for unit tests;
  - `ledger`: a guard that only JSON reaches Drunix's SQL state;
  - `policy`: key-level policy building.
- **`app/`:** an API that reports health.
- **[`docs/DRUNIX-NOTES.md`](docs/DRUNIX-NOTES.md):** what we measured on Drunix, including memory.

## Run it

```sh
make up      # start the network (needs Docker; about 3.5 GiB of memory)
make smoke   # prove it: 3-of-4 commits, policy rejection, private data, JSON guard
make test    # unit tests (Go 1.24+)
make reset   # wipe everything
```

## Licence

[Apache-2.0](LICENSE), matching Drunix.
