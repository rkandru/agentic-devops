# 07: Run Artifacts in S3

**What to build:** Every Run leaves an audit trail that the Coder cannot tamper with. On every terminal transition, the Dispatcher writes the Run's transcript, Submissions, Run Results and CI evidence to the ArtifactStore, under `runs/<repo>/<ticket>/<run-id>/`. The ArtifactStore gets an S3 adapter (static keys, `factory-local/` prefix).

**Blocked by:** 05

**Status:** ready-for-agent

- [x] Through Seam 1, a succeeded Run's artifacts (transcript, Submission bundle, Run Result) are present under its Run's prefix
- [ ] A Run that hands off or is cancelled also writes its artifacts
- [x] Only the Dispatcher writes artifacts; the Coder has no path to the ArtifactStore
- [x] The S3 adapter writes to the configured bucket and prefix (checked against real S3 or an S3-compatible test double)

**Left open:**
- Hand-off and cancelled Runs do not write artifacts yet, because those transitions do not exist (tickets 08 and 11). Both must end through `Dispatcher.finish`, which writes the transcript and `result.json` before moving the Run to its terminal state.
- The Session id is recorded only after `StartSession` returns. A Coder that calls `report_result` before then makes `finish` ask the runtime for the transcript of Session `""`. The scripted Coder's `Transcript` hides this by treating `""` as the Session being started. Fix when the real AgentRuntime adapter is written, for example by recording the id before the first Turn can run.
- CI evidence is not written, because CI Rounds arrive in ticket 12.
- The S3 test double uses `chrislusf/seaweedfs:latest`; pin a tag.
