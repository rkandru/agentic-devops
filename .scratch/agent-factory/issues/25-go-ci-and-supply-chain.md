# 25: CI and supply chain for the Go code

**What to build:** Every change to `src/factory-dispatcher/` is built and tested by CI, and the image is scanned and signed.

From the roadmap: C10.

**Blocked by:** none

**Status:** ready-for-agent

- [ ] A GitHub Actions workflow runs `go vet`, `go build` and `go test -race ./...` on pull requests (the Postgres and S3 tests need Docker for their containers)
- [ ] The workflow fails on a Go vulnerability finding and a disallowed licence
- [ ] The image build produces an SBOM and a signature, and publishes the digest the deploy script takes
- [ ] The workflow's check is added as a required check on `main` for this repo

Notes: nothing runs the ~1,900-line test file today except by hand.
