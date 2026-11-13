# Capital Jaal

*Jaal* means net. Capital Jaal is a shared network on [Drunix](https://github.com/npci/drunix) that enforces one rule across every institution claiming value from an Indian MSME's receivables:

> **Everything claimed against a thing can never exceed the thing.**

The main case is a **domestic** GST invoice to an Indian buyer. Today the same invoice can be:

- financed by two lenders;
- financed by one lender and pledged as collateral to another;
- covered twice by the same guarantee.

The only safeguard before money moves is the seller's declaration. Capital Jaal turns that declaration into a rule enforced by the banks' own Drunix nodes. Foreign-currency invoices add one more claim type under the same rule: FX hedges, checked across all banks.

## Status

Early skeleton. There are two Go modules:

- **`chaincode/rules`:** the core invariant (a capacity bucket that claims draw down), with tests.
- **`app/`:** an API that reports health.

## Run the tests

```sh
make test
```

Or run `go test ./...` inside `chaincode/` and inside `app/`. This needs Go 1.24 or later.

## Licence

[Apache-2.0](LICENSE), matching Drunix.
