# Capital Jaal

*Jaal* means net. Capital Jaal is a shared network on [Drunix](https://github.com/npci/drunix) that enforces one rule across every institution claiming value from an Indian MSME's receivables:

> **Everything claimed against a thing can never exceed the thing.**

The main case is a **domestic** GST invoice to an Indian buyer. Today the same invoice can be:

- financed by two lenders;
- financed by one lender and hypothecated as security for another lender's credit line;
- covered twice by the same guarantee.

The only safeguard before money moves is the seller's declaration. Capital Jaal turns that declaration into a rule enforced by the banks' own Drunix nodes. Foreign-currency invoices add one more claim type under the same rule: FX hedges, checked across all banks.

Everything in the demo is fictional: the companies, people, GSTINs and LEIs (built so they can't be valid), invoices and payments. No money moves. The capacity estimate is indicative and uncalibrated, not a credit decision or an offer of finance.

## Live demo

**[https://demo.voidbender.com](https://demo.voidbender.com)**: the full network (4 organisations, 3 Raft orderers) running on AWS Mumbai.

**Demo video (3 min):** [watch on Google Drive](https://drive.google.com/file/d/1ouXvUfLOGtoDcYXRXCwfRCILPsuGChzy/view?usp=sharing)

1. Click **Start a workspace**. It seeds in about 25 seconds; every step is a real committed transaction.
2. Open **Demo mode** and click **Set up all three**.
3. On each card, click **Open as BankB** and make the claim below. Each form opens with a suggested amount: select it and type over it.

| Card | Action | Amount | Result |
|---|---|---|---|
| Accepted | Reserve financing | `500000` | Accepted, ₹1,00,000 left |
| Refused | Reserve financing | `500000` | Refused: `INSUFFICIENT_AVAILABLE` |
| Export | Book a hedge | `30000`, then `10000` | Refused: `HEDGE_EXCEEDS_EXPOSURE`, then Accepted |

**Set up again** on any card gives a fresh invoice. **Nodes and health** shows all four organisations at the same block.

## The demo in three scenarios

Demo mode sets up each scenario's starting state as real transactions on a fresh invoice. The presenter then makes the deciding claim by hand, signed in as BankB.

| | Scenario | Starting state | BankB's click | Result |
|---|---|---|---|---|
| **1** | Accepted | A ₹10 lakh invoice, ₹4 lakh already funded by BankA | Reserve ₹5 lakh | `COMMITTED`, ₹1 lakh left |
| **2** | Refused | A ₹10 lakh invoice, ₹7 lakh already funded by BankA | Reserve ₹5 lakh | `INSUFFICIENT_AVAILABLE`: only ₹3 lakh left |
| **3** | Export | A US$50,000 export invoice, US$40,000 already hedged at BankA | Hedge US$30,000, then US$10,000 | `HEDGE_EXCEEDS_EXPOSURE`, then `COMMITTED` |

BankB never sees BankA's claim, only what is still available on the invoice.

## What a bank and a buyer do with it

The rule protects each claim when it is made. Four screens put the same ledger to work after that. Each is computed by rules (`app/internal/insight`) from the viewer's own organisation's database, with no AI involved.

| Screen | Who | What it shows |
|---|---|---|
| **Drawing power and warnings** | a lender | The drawing power of a cash-credit line, built from the MSME's invoices on the network rather than its monthly book-debt statement. The waterfall starts from the declared statement, takes out what the network does not show, then other lenders' claims, the bank's own invoice financing and ineligible invoices (not accepted, disputed, overdue, too old, no consent), then the margin. One button takes a charge (hypothecation) on every unclaimed eligible amount. Each charge is an ordinary write checked by the rule, so from then on another lender's claim on that value is refused. |
| **Whom to pay** (on each invoice) | the buyer, and the supplier | Whom the invoice is owed to, by the rule `ReportPayment` applies: the supplier until it is financed, then the financier. With several financiers, the largest. It also gives the rails and the evidence each produces (UTR for NEFT, RTGS, IMPS and UPI; mandate reference for NACH; UETR for cross-border), a simulated collection account per invoice, and the reference to quote. The buyer can enter its real UTR when reporting payment. |
| **Track record** | the MSME, and lenders it has consented to | Invoices, acceptance, on-time payment confirmed on the network, financings repaid through it, and open claims, all counted from ledger records. Withdrawing every consent stops a lender seeing it. |
| **Early warnings** | the same | Refused over-claims against the MSME's invoices across all lenders in the last 7 days (lenders not named); invoices above declared GST turnover; a sudden jump in invoices to one buyer; disputed and overdue invoices. These are pointers to look at, not decisions. |

The margin and the age limit are the bank's policy inputs; the defaults (25%, 90 days) are illustrative. The book-debt statement and declared turnover are fictional demo inputs held off-ledger. In a pilot they would come from the bank's own records and, with consent, from GST returns. The refusal log that feeds the warnings is the app's own. In a pilot each bank would publish its refusals to the network as pseudonymous events.

## Architecture

Four organisations (BankA, BankB, Trade, Network) and a three-node Raft ordering service, on unmodified Drunix v1.0.0. The diagram shows one organisation in full; the other three have the same nodes.

```mermaid
flowchart LR
  visitor([Visitor]) -->|HTTPS| caddy[Caddy]
  caddy --> app[App: API and UI]

  subgraph org [One organisation, e.g. BankA]
    lite[Lite Peer<br/>endorses, runs chaincode]
    commit[Committing Peer<br/>checks blocks, commits]
    vscc[Validation Service x2<br/>checks endorsement policy]
    keydb[(KeyDB<br/>private data in transit)]
    ydb[(YugabyteDB<br/>SQL world state)]
    commit --> vscc
    commit --> ydb
    lite --> keydb
    lite -. reads state .-> ydb
  end

  cc[Chaincode service<br/>the rules]
  orderers[[3 Raft orderers]]

  app -->|signs as the participant's org| lite
  lite <--> cc
  app -->|endorsed transaction| orderers
  orderers -->|blocks| commit
  app -. SQL, committed state only .-> ydb
```

**A write:** the app signs as the participant's own organisation and asks Lite Peers of three of the four organisations to simulate the chaincode and sign. The orderers put the transaction in a block. Each organisation's Committing Peer has its Validation Services check the endorsements, runs the version check (MVCC) and commits to its own YugabyteDB. The app answers `COMMITTED`, `REJECTED`, `INVALID` or `FAILED`, with a code, the block and timings, once every organisation's database shows the result.

**A read:** SQL on the viewing organisation's own database, filtered to what that participant needs to know.

**What each organisation's database holds.** Every organisation's copy of the shared state has every claim: its type, its amount, the bank that holds it and that bank's pseudonymous participant ID. It has to: each organisation's peers check the rule and the holder on every write. The screens hide a competitor's claims, but the shared state does not. Loan terms and hedge rates are different: they live in each bank's private collection, and BankB's database holds only their hash. Names, GSTINs and documents are not on the ledger at all. Hiding who holds a claim from competing banks' own databases is a pilot step.

## Run it

```sh
make up      # start everything (needs Docker and about 4 GiB of free memory), then open http://127.0.0.1:8480
make smoke   # prove the network: 3-of-4 commits, policy rejection, private data, JSON guard
make verify  # end to end: scenarios 1-3, parity checks, contested pairs, failure tests, latency
make test    # unit tests (Go 1.24+)
make reset   # wipe everything
```

After changing the chaincode, re-vendor it into the app: `cd app && go mod vendor`.

To put it on a public server with HTTPS, see [docs/DEPLOY.md](docs/DEPLOY.md).

## AI explanations (optional, advisory)

With `OPENROUTER_API_KEY` set (in a git-ignored `.env`, or `/etc/capitaljaal.env` on a server), two buttons appear. Without a key, nothing about them is shown.

- **Explain this refusal**, inside a refused write's outcome: why the network said no, and what would fit instead.
- **Summarise my position**, at the top of Home: what needs you, then where your invoices stand.

The rules decide; the model only puts their decision into words. It is never on the write path, and it is called only when someone clicks.

- **It sees only what you see.** The facts sent to the model are built from the same need-to-know view as the screen. BankB's facts say "claims not shown to you: ₹7,00,000", never who holds them, because the model never receives that. Each answer has a "What the AI was given" panel showing exactly what was sent.
- **It does no arithmetic.** Totals and shortfalls are computed in Go, in paise, and given to the model as text.
- **Every figure is checked.** Each amount, date, ID and number in a reply must appear in the facts (₹3 lakh and ₹3,00,000 count as the same). A reply that fails is retried once, then withheld.
- **Rupees on a dollar invoice, computed in code.** Foreign-currency facts carry rupee equivalents at the network's attested reference rate (never a bank's private forward rate), rounded to ₹1,000 and called indicative. A stale rate gives none.
- **It costs nothing and is capped.** It uses free OpenRouter models, with fallbacks (`AI_MODEL`, comma-separated). Answers are cached for 30 minutes; each public address gets 20 an hour and the server 300 a day (`AI_CALLS_PER_HOUR`, `AI_CALLS_PER_DAY`).

The capacity estimate stays rules-based, with no AI. On the demo, the facts go to OpenRouter's free models, which is acceptable only because every record is fictional. For a pilot, each bank would run the model inside its own boundary rather than send its view to an outside service.

## What was measured

On the demo server (AWS Mumbai, 2 vCPUs, 8 GiB of memory, all 29 containers on the one host), on 16 November 2026. Reproduce with `python3 verify.py --pairs 1000`.

| Measured | Result |
|---|---|
| End-to-end checks (`verify.py`) | 42 of 42 passed, in 32 minutes |
| Contested races: BankA and BankB reserve against the same invoice at once | 1,000 of 1,000 had exactly one winner; every loser was refused by Drunix's version check (`MVCC_READ_CONFLICT`) |
| Over-claiming after those races | None, on any invoice, in any organisation's database |
| One Raft orderer stopped | Writes still committed |
| One of the two Validation Services stopped in every organisation | Writes still committed, all four organisations in step |
| Memory, all containers, after the run | 2.8 GiB (YugabyteDB 1.9 GiB of it); no swap used |
| Start from a wiped ledger (images already built) | 63 seconds to a healthy API; a visitor's workspace seeds in about 27 seconds |
| Server reboot | Network back and healthy with the ledger intact, with no manual step |

Latency of the 4,014 writes committed in that run, with up to eight in flight at once:

| Stage | Median | 95th percentile |
|---|---|---|
| Endorsement by three organisations | 179 ms | 276 ms |
| Ordering to validated commit | 2,077 ms | 2,131 ms |
| Then, until the caller's own database shows it | 4 ms | 10 ms |
| Then, until all four databases show it | 99 ms | 186 ms |

A write takes about 2.3 seconds end to end, nearly all of it between ordering and validated commit; the block cut is set to 0.5 seconds. Throughput was not measured. The findings behind these numbers are in [docs/DRUNIX-NOTES.md](docs/DRUNIX-NOTES.md).

## What is in the repository

- **`docker-compose.yml`:** the network: 29 containers, plus the chaincode service and the app.
  - 3 Raft orderers;
  - 4 organisations, each with a Lite Peer, a Committing Peer, 2 Validation Services, KeyDB and YugabyteDB;
  - the app, the only service published, on `127.0.0.1:8480`.
- **`chaincode/`:**
  - `contract`: the business rules:
    - participants and roles bound to organisations;
    - the invoice lifecycle, and the MSME's purpose-bound consent;
    - financing reservations (expiry, limits, partial commit), and reduction, release and transfer by the holder only;
    - charges over an invoice by hypothecation, as security for a credit line, drawing on the same value as financing (the code calls these `PLEDGE` claims; receivables are not goods, so legally they are hypothecated, not pledged);
    - guarantees, with cover that can't be drawn twice or beyond its ratio;
    - two-sided payment evidence, whose confirmation closes every claim and its cover in one transaction;
    - foreign-currency invoices: attested reference rates (refused when stale), FX hedges that across all banks can never exceed the invoice's exposure, an export realisation deadline;
    - private loan and hedge terms, and an audit record on every write;
    - a randomized test that checks the rule after every commit, for every claim type, including cross-organisation races;
  - `rules`: the core rule;
  - `model`: one data model under every claim type;
  - `codes`: every rejection code, each with a plain-language reason;
  - `memledger`: an in-memory ledger with Drunix's commit behaviour, for unit tests;
  - `ledger`: a guard that only JSON reaches Drunix's SQL state.
- **`app/`:** one process, one gateway connection per organisation:
  - `fabric`: signing, submission and the four outcomes;
  - `state`: SQL reads on the viewing organisation's own database;
  - `offledger`: names, GSTINs, documents and payment references, kept off the ledger and erasable;
  - `risk`: the capacity estimate (rules-based, explained, no AI);
  - `explain`: the optional AI explanations: facts, the number check, limits, the OpenRouter client;
  - `api`: per-visitor workspaces, need-to-know views, the race, Demo Mode, the write limit;
  - `web`: the UI, plain HTML, CSS and JavaScript embedded in the binary.
- **`deploy/`, `docker-compose.deploy.yml`:** the public layer: Caddy with automatic HTTPS, and a start script.
- **`verify.py`:** the end-to-end check against a running network.
- **`.github/workflows/`:** `ci` (tests with the race detector, vet, format, vendoring, restricted names, secret scan), `e2e` (the whole network and `verify.py` on a runner), `images` (build and push), `deploy` (manual, through OIDC and SSM).

## Documents

- [docs/DRUNIX-NOTES.md](docs/DRUNIX-NOTES.md): what we found running on Drunix v1.0.0, with evidence.
- [docs/COMPLIANCE.md](docs/COMPLIANCE.md): which Indian laws and rules apply, how the design responds, and what a pilot still needs.
- [docs/DEPLOY.md](docs/DEPLOY.md): running it on one server.
- [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md): third-party software and licences.

## What it does not claim

- That it eliminates fraud. It closes one gap: institutions claiming the same value without seeing each other.
- That a ledger record has legal effect or priority. It is not a registry and not a payment system.
- That competitors cannot see who holds a claim in their own databases. Only loan terms and hedge rates are private; the screens hide the rest.
- A working-capital bank's floating charge over all book debts. Claims here are per invoice.
- Key-level endorsement: Drunix v1.0.0 stores the policy but does not enforce it, so holder control is enforced in chaincode under the 3-of-4 policy.
- Throughput. Latency was measured; capacity was not.
- A multi-host deployment. The demo runs every organisation on one server, and one app process holds every simulated participant's key.

## Licence

[Apache-2.0](LICENSE), matching Drunix.
