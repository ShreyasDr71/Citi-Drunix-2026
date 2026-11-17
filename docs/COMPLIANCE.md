# Law and regulation: what applies, what the design does, what a pilot still needs

This is the builders' own reading, not legal advice. Where a point rests on commentary instead of the primary text, it says so. A pilot needs legal review before it handles real data.

**The prototype as built:** all data is simulated, no money moves, no real institution takes part, and nobody receives a credit decision. The sections below matter for what Capital Jaal claims and for the path to a pilot.

## What the ledger attests, and what it does not

A record on the ledger proves who said something, when, and that the network's rules accepted it. It does not prove the statement is true in the outside world.

| On the ledger | Attested by | The network checks | The network cannot check |
|---|---|---|---|
| An invoice exists | The MSME | It is not a duplicate; the buyer accepted it | That goods were delivered |
| A financing claim, charge (hypothecation) or hedge | The bank that holds it | Total claims never exceed the invoice; consent; holder-only changes | That the bank paid out, or booked the hedge in its own systems |
| Guarantee cover | The guarantee provider | Cover is not drawn twice or beyond its ratio | That the guarantee is enforceable |
| A payment happened | Buyer reports, payee confirms | Each reference is used once; it is owed to the current holder | That money reached the account (the evidence sources are simulated) |
| A reference exchange rate | The Network organisation's rate publisher | It is recent enough; every endorser reads the same value | That the rate matches the market (no live feed is connected) |

The rate fix is an attestation boundary of its own: chaincode never reads the internet, so a foreign-currency rule is only as good as the published rate. Rates are used for valuation and for the hedge-versus-exposure check, never for dealing.

In the demo, one process holds every simulated participant's signing key. In a pilot each institution would run its own client against its own node.

## Rules that shape the design

### Credit information (the largest finding)

The Credit Information Companies (Regulation) Act 2005 lets only RBI-registered companies carry on the business of credit information, and its definition covers loans granted by a credit institution, security taken and guarantees furnished. A live network that tells one lender what another has financed is sharing credit information.

- **Design response:** data minimisation, in two layers.
  - **On screen (need-to-know views):** a competing lender sees how much of an invoice is still available, and its own claims, but not who holds the rest.
  - **In each organisation's database:** every claim's type, amount, holding bank and pseudonymous holder ID are in the shared state, because each organisation's peers check the rule and the holder on every write. Only loan pricing and hedge rates are private (a hash elsewhere). Hiding the holder from competitors' own databases (for example, a commitment the holder opens privately) is a pilot step, and the prototype does not claim it. Every lender's access is gated by the MSME's consent, which names the lender, the purpose and an expiry date, and can be withdrawn.
- **A pilot still needs:** an operator that is, or works under, a registered credit information company or another structure RBI permits (for example its Regulatory Sandbox), with legal review.

### Payment systems

The Payment and Settlement Systems Act 2007 requires RBI authorisation to operate a payment system.

- **Design response:** Capital Jaal never initiates, clears, nets or settles a payment and holds no money balance. It records evidence that a payment happened elsewhere. The "release in one transaction" releases ledger claims, not funds. The UI says "payment evidence".

### Receivables finance: TReDS, factoring and the central registry

RBI's Trade Receivables Discounting System Directions (issued 23 June 2026) keep a seller undertaking that the receivable is not financed elsewhere, and have the platform file the assignment with the central registry (CERSAI). The Factoring Regulation Act 2011 requires assignments to be filed there.

- **Design response:** Capital Jaal is a check before commitment that sits beside those systems. It is not a TReDS platform (no auction, no discounting) and not a registry: it gives no legal priority, and never says "registered" or "perfected". The seller's undertaking still exists; the network makes it checkable.
- **Wording:** receivables are actionable claims, not goods, so they cannot be pledged in the Contract Act sense; they are hypothecated, charged or assigned. The UI and these documents say "charge (hypothecation)". The code keeps the name `PLEDGE` for the claim type.
- **Not modelled:** a working-capital bank's floating charge over all of an MSME's book debts, which in practice is the main conflict with a factor buying a single invoice. It would be one more claim type drawing on every invoice of the MSME; the prototype models claims per invoice only.
- **A pilot still needs:** adapters that carry a TReDS factoring-unit reference and a CERSAI reference as evidence on a claim.

### Foreign exchange

Only authorised dealer banks may offer hedges. RBI's A.P. (DIR Series) Circular No. 25 of 10 October 2026 has the bank obtain the customer's undertaking that the same exposure is not hedged with another authorised dealer, stating amounts already booked elsewhere when an exposure is hedged in parts. Export proceeds must be realised within a set period: commentary on the 2026 export and import regulations gives nine months, and twelve for exports invoiced in rupees, from 1 October 2026 (not checked against the gazette text).

- **Design response:** the platform records hedges that banks report. It never quotes, deals or books foreign exchange. Hedges across all banks cannot exceed the invoice's exposure, which is exactly what the undertaking promises. An export invoice carries its realisation deadline (nine months from the export date), and the capacity estimate flags one that is near or past.
- **Not covered:** the twelve-month period for rupee-invoiced exports (a rupee invoice is treated as domestic), and reporting to RBI's export monitoring system, which stays the bank's duty.

### Personal data

Many MSMEs are sole proprietors, so their names, GSTINs and invoices are personal data under the Digital Personal Data Protection Act 2023. The 2025 Rules were notified in mid-November 2025 and phase in: consent-manager registration after one year, and most obligations, including erasure, after eighteen months (about May 2027). An append-only ledger conflicts with erasure.

- **Design response:** no personal data goes on the ledger. It holds keyed fingerprints and pseudonymous participant IDs. Names, GSTINs, invoice documents and payment references live in an off-ledger store that supports deletion; once a subject's key is deleted there, the ledger's fingerprints can no longer be linked to it. `verify.py` proves a fingerprint resolves, is erased, and then no longer resolves. While the key exists, a keyed fingerprint is arguably still personal data (it is pseudonymised, not anonymised), so the claim is only that it becomes unlinkable once the key is deleted. Whether that satisfies erasure has not been legally reviewed.
- **A pilot still needs:** notices, a grievance route, breach reporting, and hosting decisions. The demo is hosted in India (AWS Mumbai).

### Electronic records and signatures

Ledger signatures are participant attestations, not electronic signatures recognised under the Information Technology Act 2000. A pilot would carry an eSign or digital-signature reference for the buyer's acceptance, and an evidence certificate under the Bharatiya Sakshya Adhiniyam 2023 for records produced in a dispute (the section number was not checked against the Act).

### Lending decisions

The capacity estimate is a rules-based illustration with no AI. It is uncalibrated and labelled "indicative estimate", never a limit, offer or sanction. No lending happens in the app. A regulated lender that used such a figure would remain bound by RBI's digital lending rules and its own credit process.

### Late payment to MSMEs

The MSMED Act 2006 (sections 15 and 16) protects **micro and small** suppliers only, not medium enterprises. A buyer must pay on the agreed day, which can be at most 45 days after acceptance, or within 15 days if there is no written agreement; late payment carries compound interest at three times the RBI bank rate. The tax rule was section 43B(h) of the Income-tax Act 1961, applying from FY 2023-24: the buyer cannot deduct the expense until it pays. The Income-tax Act 2025, in force from 1 April 2026, carries it forward as section 37(2)(g) (according to a Finance Ministry parliamentary reply; not checked against the enacted text).

Capital Jaal flags buyers whose accepted invoices are paid after 45 days and feeds that into the capacity estimate. It does not apply the 15-day period, and it does not check whether the supplier is micro, small or medium: all demo suppliers are treated as micro or small.

### Wording, competition and names

- **No "token":** claims are ledger records of assignments between onboarded institutions, changed only under chaincode rules. They are never offered to investors or the public.
- **Competition Act 2002:** competitors exchange no price information. Pricing stays private, and need-to-know views hide competitors' claims and identities.
- **No real entities:** every company, person, GSTIN and LEI in the demo is fictional. Identifiers are built so they cannot be valid, and every invoice document is marked simulated.

## Who could operate it

RBI's Regulatory Sandbox has already passed a bank-owned, blockchain-based MSME supply-chain finance product (fifth cohort exit, 14 August 2025). That shows a regulator-accepted route for shared infrastructure of this kind. Capital Jaal's rule (claims never exceed the underlying value, across institutions and claim types) could run under such an operator or under a registered credit information company, with consortium governance. It complements those utilities; it does not replace them.

In the network's own terms, the operator runs the **Network** organisation: operations, reference rates and guarantee cover. The banks co-sign every write (3 of 4 organisations), so the operator cannot change a claim alone and every bank keeps its own copy to audit. The design assumes a trusted national operator; what it removes is the operator's ability to edit records on its own.

## What Capital Jaal does not claim

- That it eliminates fraud. It closes one gap: several institutions claiming the same value without seeing each other.
- That a ledger record has legal effect, or priority over a registry filing.
- That any figure in the capacity estimate is calibrated.
- That Drunix enforces a holder's key-level endorsement: v1.0.0 stores the policy but does not apply it ([DRUNIX-NOTES](DRUNIX-NOTES.md), finding 6). Holder control is enforced in chaincode under the 3-of-4 policy.
- Throughput. Latency was measured; capacity was not.
- A multi-host deployment. The demo runs every organisation on one server.

## Sources

- RBI, Trade Receivables Discounting System Directions 2026: https://rbi.org.in/Scripts/BS_ViewMasDirections.aspx?id=13526
- RBI, A.P. (DIR Series) Circular No. 25, 10 October 2026: https://rbi.org.in/Scripts/NotificationUser.aspx?Id=13737&Mode=0
- RBI press release, Regulatory Sandbox fifth cohort exit: https://www.rbi.org.in/scripts/BS_PressReleaseDisplay.aspx?prid=61033
- Export realisation period (commentary): https://www.scconline.com/blog/post/2026/09/29/rbi-amends-fema-export-import-goods-services-regulations-2026/
- Data protection rules, phased start (commentary): https://www.azbpartners.com/bank/update-indias-digital-personal-data-protection-framework-comes-into-effect/
