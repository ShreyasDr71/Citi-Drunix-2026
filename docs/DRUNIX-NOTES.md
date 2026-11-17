# Running on Drunix v1.0.0: what we measured

Everything here was observed on this repository's network: 4 organisations, 3 Raft orderers, and 29 containers. Findings 1 to 13 were first seen on Docker Desktop; findings 14 to 16 and the second memory table come from the demo server (AWS Mumbai, 2 vCPUs, 8 GiB) on 16 November 2026. Reproduce with `make up && make smoke`, and `python3 verify.py --pairs 1000`. Drunix itself is unmodified.

## Network shape

Each organisation (BankA, BankB, Trade, Network) runs:

| Node | Role |
|---|---|
| `peer0` | **Lite Peer.** Endorses, runs chaincode, hosts the gateway. Keeps no local ledger. |
| `peer1` | **Committing Peer.** Checks blocks, runs MVCC, commits to the org's own YugabyteDB. |
| `vscc1`, `vscc2` | **Validation Service.** Two stateless instances behind one DNS name. |
| KeyDB | Transient store for private data. |
| YugabyteDB | SQL world state. |

The ordering service is 3 Raft orderers.

## Findings

| # | Finding | Evidence | What we do about it |
|---|---|---|---|
| 1 | **Every state value must be valid JSON.** Drunix stores values in a JSON column. A non-JSON value fails the SQL write at commit (`invalid input syntax for type json`). The Committing Peer then can't reopen the channel, so one bad write halts every org's ledger at that block. | Seen on the first smoke run. The peers stopped at block 9, and the block can't be removed from the chain. | All chaincode writes go through `chaincode/ledger`, which refuses non-JSON **at endorsement**, before anything is ordered (`STATE_VALUE_NOT_JSON`). The smoke test proves it. |
| 2 | **Stored JSON comes back normalised.** `{"rate":"11.5%"}` is read back as `{"rate": "11.5%"}`. | Smoke test, private-data read. | Never hash or byte-compare raw bytes read from state. Decode first and use a canonical encoding. Tests compare decoded JSON. |
| 3 | **A 3-of-4 endorsement policy is enforced at validation.** A write endorsed by only 2 orgs is ordered, then marked `ENDORSEMENT_POLICY_FAILURE` by the Validation Service. | Committing Peer and Validation Service logs; smoke test check 2. | Used as designed. |
| 4 | **Validation Service round-robin works.** The Committing Peer dials one gRPC address with round-robin load balancing (`core/committer/txvalidator/v20/vscc_service/connection.go`). Two instances sharing one Docker DNS alias split the load evenly. | Exactly 8 `ProcessVscc` calls on each of the two instances, in every org. | 2 instances per org, behind `vscc.<org>.jaal.test`. |
| 5 | **Raft keeps working with one orderer down.** | Stopped the leader (orderer1). orderer3 was elected, and every smoke check passed when submitting through orderer2. | Shown in the demo's resilience view. |
| 6 | **Key-level (state-based) endorsement is stored, but not enforced.** `SetStateValidationParameter` commits, and the chaincode reads the policy back (98 bytes). A later write endorsed by 3 orgs **without** the holder's org is still accepted. | Reproduced on two runs. The validator-side state adapter in Drunix leaves key metadata unimplemented (`core/committer/txvalidator/v20/plugindispatcher/custom_query_executer.go`, `GetStateMetadata`). The key-level validator then falls back to the chaincode policy. | We **don't claim** key-level endorsement. Holder control is enforced in chaincode (`NOT_THE_HOLDER`), under the 3-of-4 policy. The smoke test reports the behaviour as `INFO`, so a future Drunix release that enforces it will show up. |
| 7 | **Private data works with Drunix's KeyDB store.** Members (BankA, Trade) read `bankATerms`; BankB gets an error, and only a hash. | Smoke test check 4. | Loan terms and hedge rates go into per-bank collections. |
| 8 | **Gossip log noise.** Committing Peers log `failed classifying identity` for other orgs' Lite Peers. Commits, validation and private data are unaffected. | Committing Peer logs. | Ignored; noted here so nobody chases it. |
| 10 | **The gateway won't send private data to orgs outside the collection, but a 3-of-4 policy needs one.** A write carrying terms in the transient map fails with `requires endorsement from organisation(s) that are not in the distribution policy of the private data collection(s)`. | First live seed, `CommitReservation`. | The API names the endorsers for such writes: the caller's bank, Trade and Network (3 of 4). The competing bank's peers never receive the terms. Network's Lite Peer executes the transaction, so it holds the terms in memory and its transient store until commit, but doesn't store them; we say so rather than claim otherwise. |
| 11 | **Each org's Lite Peer reads its own org's state, and orgs commit independently.** Right after a commit is visible in the caller's database, another org's endorser can still read the old state (`RESERVATION_NOT_FOUND` on a claim just created). | Live seed: reserve then commit, back to back. | The API returns `COMMITTED` only once the caller's own database shows the transaction, then also waits for the other three (`allVisibleMs`, usually under 10 ms more). |
| 12 | **Ordering can fail briefly when an orderer stops.** The first submission after stopping one orderer failed with an unreachable node. | `verify.py` failure test. | The API resends the same signed transaction to ordering (up to 5 times, with backoff). It has the same ID, so it can commit at most once. With one orderer down, writes then commit. |
| 13 | **About 2.1 s from submission to validated commit, per transaction.** Peers commit a block in 0.1 to 0.2 s; the rest is ordering (0.5 s block cut), delivery and validation through the Validation Service. Endorsement takes about 20 ms (about 200 ms with private data). | Demo Mode timings, peer logs. | Shown honestly in every result. Seeding a workspace takes about 25 s because steps run in parallel where they touch different records. |
| 14 | **A stopped Validation Service does not stop commits.** With one of the two instances stopped in every organisation at once, the Committing Peers kept validating through the remaining instance. | `verify.py` failure test on the server: an invoice registered, accepted, consented and reserved (4 writes) in 8.6 s, all four organisations in step. | Two instances per organisation are kept, and the test runs in `verify.py`. Stopping both was not tested. |
| 15 | **Cross-organisation races always have exactly one winner.** BankA and BankB each reserve against the same invoice at the same instant, through their own Lite Peers. | 1,000 of 1,000 races on the server: one `COMMITTED`, one `MVCC_READ_CONFLICT`; no invoice over-claimed in any organisation's database. | Checked by `verify.py`'s contested pairs. The loser's retry is refused by the rule (`INSUFFICIENT_AVAILABLE`). |
| 16 | **Latency under load matches finding 13.** Across 4,014 committed writes with up to eight in flight: endorsement 179 ms median (276 ms at the 95th percentile); ordering to validated commit 2,077 ms (2,131 ms); then 4 ms until the caller's database shows it and 99 ms until all four do. | `verify.py --pairs 1000` latency summary. | The time from ordering to validated commit barely moves with load, so it is set by the pipeline, not by our chaincode. Throughput was not measured. |

## Memory (finding 9)

Measured after a full smoke run, with the network idle:

| Component | ×4 orgs | Total |
|---|---|---|
| YugabyteDB | about 610 MiB each | 2,460 MiB |
| Lite Peers | about 90 MiB each | 362 MiB |
| Committing Peers | about 94 MiB each | 375 MiB |
| Validation Services (8) | about 25 MiB each | 203 MiB |
| KeyDB | 13 MiB each | 53 MiB |
| Orderers (3) | | 97 MiB |
| Chaincode service | | 10 MiB |
| **All 29 containers** | | **3,560 MiB (3.48 GiB)** |

This fits an 8 GB server with headroom for the app, so the 4-organisation layout is kept.

On the demo server, measured right after the 1,000-pair run (about 4,000 transactions on the ledger):

| Component | Total |
|---|---|
| YugabyteDB (4) | 1,871 MiB |
| Committing Peers (4) | 331 MiB |
| Lite Peers (4) | 322 MiB |
| Orderers (3) | 154 MiB |
| Validation Services (8) | 118 MiB |
| KeyDB (4) | 39 MiB |
| App, chaincode service, Caddy | 31 MiB |
| **All containers** | **2,866 MiB (2.8 GiB)** |

The server reported 3.8 GiB in use of 7.8 GiB, and its swap file was never touched.
