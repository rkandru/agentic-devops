# 07: Run Artifacts in S3

**What to build:** Every Run leaves an audit trail that the Coder cannot tamper with. On every terminal transition, the Dispatcher writes the Run's transcript, Submissions, Run Results and CI evidence to the ArtifactStore, under `runs/<repo>/<ticket>/<run-id>/`. The ArtifactStore gets an S3 adapter (static keys, `factory-local/` prefix).

**Blocked by:** 05

**Status:** ready-for-agent

- [ ] Through Seam 1, a succeeded Run's artifacts (transcript, Submission bundle, Run Result) are present under its Run's prefix
- [ ] A Run that hands off or is cancelled also writes its artifacts
- [ ] Only the Dispatcher writes artifacts; the Coder has no path to the ArtifactStore
- [ ] The S3 adapter writes to the configured bucket and prefix (checked against real S3 or an S3-compatible test double)
