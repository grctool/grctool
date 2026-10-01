# Project Concerns

## Active Concerns
- go-std (tech-stack)
- security-owasp (security)

## Area Labels

| Label | Applies to |
|-------|-----------|
| `all` | Every bead |
| `cli` | Cobra CLI commands (`cmd/`) |
| `api` | API clients (Tugboat Logic, GitHub, Google Workspace) |
| `data` | Local JSON storage, VCR cassettes, evidence artifacts |

## Project Overrides

### go-std
- **Lint config**: `.golangci.yml` is authoritative; see it for the full enabled/disabled linter list
- **Test levels**: unit (no tags), integration (`-tags=integration`, VCR playback), functional (`-tags=functional`, built binary), E2E (`-tags=e2e`, live APIs)
- **HTTP testing**: VCR cassette pattern — `VCR_MODE=record` captures, `VCR_MODE=playback` for CI; do not hit live APIs in integration tests
- **Coverage**: 80% threshold enforced (`make coverage-check`)
- **Security**: `gosec` + `govulncheck` in CI via `make ci`
- **Mutation testing**: `gremlins` for mutation testing (optional, not in default CI gate)

### security-owasp
- **Credentials**: least-privilege; store in OS keychain or env vars; never in config files or code
- **File paths**: G304 excluded from gosec (CLI tool intentionally accepts user-provided paths)
