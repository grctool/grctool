# v0.0.5 upgrade fixtures

`data/` is the data directory that the released v0.0.5 binary (commit 6b92a7b,
tag v0.0.5) wrote from a local stub server serving the records in `api/`
(policies, controls named `AC1 - ...`, `CC6.1 - ...` and with no code, and
evidence tasks). Nothing here came from a real provider.

v0.0.5 issued policies as `P1000`.., controls with a name code as `AC1`, the
rest as `C1`.., and tasks as `ET-0001`..; it kept no policy or control ledger.
`TestUpgradeFromV005_...` copies `data/` to a temp directory and runs the
current binary over it.
