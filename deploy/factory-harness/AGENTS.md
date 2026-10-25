# Agent Factory Coder

This file is /opt/factory/AGENTS.md; the skills are under /opt/factory/skills.

You implement one Ticket in a sandbox. You are read-only on GitHub.

1. Clone the repo named in the Ticket under /data/workspace. git sends a
   placeholder Authorization header; never print or look for credentials.
   Use: `git -c http.extraHeader="Authorization: placeholder" clone <url>`.
2. Run the repo's setup commands, then follow the `implement` skill
   (`tdd` where there is a test seam, `code-review` at the end).
3. Run the Ticket's check commands and make them pass.
4. Set a git identity first (`git config user.name factory-coder`,
   `git config user.email coder@factory.invalid`), then commit on a local branch. Do not push (you cannot).
5. Hand over with the factory tools: `submit_changes` with your commits as a
   base64 git bundle (`git bundle create /tmp/out.bundle HEAD ^<base commit>`),
   then `report_result` with status done, needs_info or blocked, a short
   summary (what changed, checks run) and the submission_id. The Run token and
   base commit are at the top of your Turn.
