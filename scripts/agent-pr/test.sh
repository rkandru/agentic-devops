#!/usr/bin/env bash
# Tests for scripts/agent-pr/agent-pr.sh, the Agent PR Workflow's logic.
# Runs the script exactly as the workflow does (inputs in env vars) against a
# fixture repo with a local bare "origin" and a fake gh that records calls.
#
#   scripts/agent-pr/test.sh            # from the repo root; needs go, git, jq
#
# It covers every refusal in ticket 05, and proves that shell metacharacters
# and ../ in any input are refused or written literally, never executed (a
# canary file that any executed input would create must never exist).
set -uo pipefail
export LC_ALL=C

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
SCRIPT="$ROOT/scripts/agent-pr/agent-pr.sh"
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
CANARY="$T/pwned"
pass=0 fail=0

go -C "$ROOT/src/agentspec" build -o "$T/agentspec" ./cmd/agentspec || { echo "build failed"; exit 1; }

# yamlget PATH: read YAML on stdin; print the whole document as JSON (".") or
# one string field (a.b). Built with agentspec's own yaml module.
mkdir -p "$T/yamlget"
sed 's#^module .*#module yamlget#' "$ROOT/src/agentspec/go.mod" > "$T/yamlget/go.mod"
cp "$ROOT/src/agentspec/go.sum" "$T/yamlget/go.sum"
cat > "$T/yamlget/main.go" <<'GOEOF'
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

func main() {
	b, _ := io.ReadAll(os.Stdin)
	var v any
	if err := yaml.Unmarshal(b, &v); err != nil {
		os.Exit(1)
	}
	if os.Args[1] != "." {
		for _, k := range strings.Split(os.Args[1], ".") {
			v = v.(map[string]any)[k]
		}
		fmt.Print(v)
		return
	}
	j, _ := json.Marshal(v)
	fmt.Println(string(j))
}
GOEOF
go -C "$T/yamlget" build -mod=mod -o "$T/yamlget/yamlget" . || { echo "yamlget build failed"; exit 1; }
YAMLGET="$T/yamlget/yamlget"

# The fixture: the real schema, Catalog and demo/hello.
FIX="$T/fixture"
mkdir -p "$FIX/schemas" "$FIX/agents/demo"
cp "$ROOT/schemas/agent-spec.schema.json" "$FIX/schemas/"
cp -R "$ROOT/catalog" "$FIX/catalog"
cp -R "$ROOT/agents/demo/hello" "$FIX/agents/demo/hello"
echo "fixture" > "$FIX/README.md"
git -C "$FIX" init -q -b main
git -C "$FIX" add -A
git -C "$FIX" -c user.name=t -c user.email=t@t commit -q -m fixture
HELLO_SHA=$(git -C "$FIX" rev-parse HEAD:agents/demo/hello/agent.yaml)

# A fake gh: records its arguments, answers the calls the script makes.
mkdir -p "$T/bin"
cat > "$T/bin/gh" <<'EOF'
#!/usr/bin/env bash
printf 'gh' >> "$FAKE/gh.log"; printf ' %q' "$@" >> "$FAKE/gh.log"; echo >> "$FAKE/gh.log"
case "$1 $2" in
  "api --paginate") if [ -f "$FAKE/open.json" ]; then cat "$FAKE/open.json"; else echo '[]'; fi ;;
  "api users/"*) echo '{"id":41898282,"login":"github-actions[bot]"}' ;;
  "api -X")
    if [ -f "$FAKE/no-actions-prs" ]; then echo "gh: GitHub Actions is not permitted to create or approve pull requests. (HTTP 403)" >&2; exit 1; fi
    for a in "$@"; do
      case "$a" in
        body=@*) cp "${a#body=@}" "$FAKE/pr-body.md" ;;
        title=*|head=*|base=*) echo "$a" >> "$FAKE/pr-fields" ;;
      esac
    done
    echo '{"html_url":"https://github.com/o/r/pull/101","number":101}' ;;
  "auth git-credential") exit 0 ;;
  *) echo "fake gh: unexpected call: $*" >&2; exit 1 ;;
esac
EOF
chmod +x "$T/bin/gh"

n=0
# fresh: a new origin and checkout for one case; sets the default inputs.
fresh() {
  n=$((n + 1))
  C="$T/case$n"
  mkdir -p "$C"
  git clone -q --bare "$FIX" "$C/origin.git"
  git clone -q "$C/origin.git" "$C/work"
  export FAKE="$C"
  : > "$C/gh.log"
  export IN_OP=create IN_TEAM=demo IN_AGENT=t05 IN_REQUESTER=user:default/jdoe IN_BASE_SHA="" IN_DRY_RUN=false IN_BASE_BRANCH=main
  export IN_SPEC_JSON='{"apiVersion":"platform.agentic/v1","kind":"Agent","metadata":{"name":"t05","team":"demo"},"spec":{"description":"Ticket 05 test agent","runtime":"kagent","prompt":"prompt.md","limits":{"monthlyBudgetUsd":5}}}'
  export IN_PROMPT='You are a test agent.'
  export ACTOR='backstage-agents[bot]' TRIGGERING_ACTOR='backstage-agents[bot]' DISPATCHERS='backstage-agents[bot], agent-builder[bot]'
  export AGENTSPEC="$T/agentspec" WORK="$C/work" GH_REPO=o/r GH_TOKEN=fake COMMIT_BOT='github-actions[bot]'
  export SHORT_ID=abc123 RUN_URL=https://github.com/o/r/actions/runs/1 TOKEN_MODE="" GITHUB_STEP_SUMMARY="$C/summary.md" GITHUB_OUTPUT="$C/output"
  rm -f "$CANARY"
}

run() { # run authorize|open
  out=$(PATH="$T/bin:$PATH" bash "$SCRIPT" "$1" 2>&1)
  rc=$?
}

ok() { pass=$((pass + 1)); }
bad() { fail=$((fail + 1)); echo "FAIL [$name]: $*"; echo "$out" | sed 's/^/    | /' | head -40; }
expect_rc() { [ "$rc" = "$1" ] && ok || bad "exit $rc, want $1"; }
expect_out() { grep -qF -- "$1" <<<"$out" && ok || bad "output lacks: $1"; }
expect_no_out() { grep -qF -- "$1" <<<"$out" && bad "output has: $1" || ok; }
branches() { git -C "$C/origin.git" for-each-ref --format='%(refname:short)' refs/heads/agent/; }
expect_nothing_opened() {
  [ -z "$(branches)" ] && ok || bad "a branch was pushed: $(branches)"
  grep -q 'api -X POST' "$C/gh.log" && bad "a pull request was opened" || ok
  [ "$(git -C "$C/work" rev-parse HEAD)" = "$(git -C "$FIX" rev-parse HEAD)" ] && ok || bad "a commit was made"
  [ -e "$CANARY" ] && bad "AN INPUT WAS EXECUTED (canary exists)" || ok
  only_our_commands
}
# refused before anything was written
expect_untouched() { [ -z "$(git -C "$C/work" status --porcelain)" ] && ok || bad "the checkout changed"; }
# Every workflow command in the output is one of ours; input-derived text sits
# between ::stop-commands::TOKEN and ::TOKEN::.
only_our_commands() {
  awk '
    tok == "" && /^::stop-commands::/ { tok = substr($0, 18); next }
    tok != "" { if ($0 == "::" tok "::") tok = ""; next }
    /^::/ && !/^::error title=agent-pr refused::/ { print "stray: " $0; bad = 1 }
    END { exit bad }' <<<"$out" && ok || bad "a workflow command outside stop-commands"
}
show() { git -C "$C/origin.git" show "$1"; }

# --- authorization --------------------------------------------------------
name="allowed bot"; fresh; run authorize; expect_rc 0; expect_out "Authorized: create agents/demo/t05"
name="human actor"; fresh; ACTOR=rkandru TRIGGERING_ACTOR=rkandru; run open; expect_rc 1
  expect_out "Dispatches from rkandru are refused"; expect_nothing_opened
  [ -s "$C/gh.log" ] && bad "gh was called" || ok
name="bot run, re-run by a human"; fresh; TRIGGERING_ACTOR=rkandru; run open; expect_rc 1; expect_out "Dispatches from rkandru are refused"; expect_nothing_opened
name="login match is case-insensitive"; fresh; ACTOR='Backstage-Agents[bot]' TRIGGERING_ACTOR=''; run authorize; expect_rc 0
name="no dispatchers configured"; fresh; DISPATCHERS=' , '; run open; expect_rc 1; expect_out "set the repo variable AGENT_PR_DISPATCHERS"; expect_nothing_opened
name="actor not a login"; fresh; ACTOR='x$(touch '"$CANARY"')'; DISPATCHERS="$ACTOR"; run open; expect_rc 1; expect_out "not a GitHub login"; expect_nothing_opened

# --- hostile inputs: refused before any use, never executed ---------------
hostile_names=(
  "../x" ".." "x/../../etc" "a/b" "\$(touch $CANARY)" "\`touch $CANARY\`" "x;touch $CANARY" "x&&touch $CANARY"
  "x|touch $CANARY" $'x\ntouch '"$CANARY" "x y" "-x" "X" "" "x'" 'x"' '${IFS}' "$(printf 'a%.0s' {1..64})"
)
for field in IN_TEAM IN_AGENT; do
  for v in "${hostile_names[@]}"; do
    name="$field=$(printf %q "$v")"; fresh; export "$field=$v"; run open; expect_rc 1; expect_out "is not a valid name"; expect_nothing_opened; expect_untouched
  done
done
for v in "\$(touch $CANARY)" "user:default/x;touch $CANARY" "user:../x" "jdoe" "group:default/team" ""; do
  name="requester=$(printf %q "$v")"; fresh; IN_REQUESTER=$v; run open; expect_rc 1; expect_out "requester must be"; expect_nothing_opened; expect_untouched
done
for v in "../main" "main;touch $CANARY" "\$(touch $CANARY)" "a..b" "-x" "main/" "x.lock" ""; do
  name="base_branch=$(printf %q "$v")"; fresh; IN_BASE_BRANCH=$v; run open; expect_rc 1; expect_out "base_branch is not"; expect_nothing_opened; expect_untouched
done
for v in "create;touch $CANARY" "\$(touch $CANARY)" "Create" ""; do
  name="op=$(printf %q "$v")"; fresh; IN_OP=$v; run open; expect_rc 1; expect_out "op must be"; expect_nothing_opened; expect_untouched
done
name="base_sha hostile"; fresh; IN_OP=update IN_AGENT=hello IN_BASE_SHA="\$(touch $CANARY)"; run open; expect_rc 1; expect_out "update needs base_sha"; expect_nothing_opened
name="dry_run hostile"; fresh; IN_DRY_RUN="\$(touch $CANARY)"; run open; expect_rc 1; expect_out "dry_run must be"; expect_nothing_opened

# Hostile text in the prompt and the Agent Spec is written literally.
name="hostile prompt and description are literal"; fresh
hostile="\$(touch $CANARY) \`touch $CANARY\` '; touch $CANARY; ' \${IFS} ../../etc/passwd
::error::injected workflow command
\`\`\` fence"
IN_PROMPT=$hostile
IN_SPEC_JSON=$(jq -cn --arg d "$hostile" '{spec:{description:$d,runtime:"kagent"}}')
run open; expect_rc 0
[ "$(show agent/demo-t05-create-abc123:agents/demo/t05/prompt.md)" = "$hostile" ] && ok || bad "prompt.md is not the literal text"
[ "$(show agent/demo-t05-create-abc123:agents/demo/t05/agent.yaml | "$YAMLGET" spec.description 2>/dev/null || true)" = "$hostile" ] && ok || bad "description is not the literal text"
[ -e "$CANARY" ] && bad "AN INPUT WAS EXECUTED" || ok
only_our_commands
name="hostile text in a dry run is fenced"; fresh; IN_DRY_RUN=true; IN_PROMPT=$hostile
IN_SPEC_JSON=$(jq -cn --arg d "$hostile" '{spec:{description:$d,runtime:"kagent"}}'); run open; expect_rc 0
grep -qF 'injected workflow command' <<<"$out" && ok || bad "the hostile text is not in the dry run"
only_our_commands; [ -e "$CANARY" ] && bad "AN INPUT WAS EXECUTED" || ok
name="hostile metadata is refused by validate, escaped"; fresh
IN_SPEC_JSON=$(jq -cn --arg n "x
::error::injected" '{metadata:{name:$n},spec:{description:"d",runtime:"kagent"}}'); run open; expect_rc 1
expect_out "The Agent Spec is invalid"; expect_nothing_opened

# --- create ---------------------------------------------------------------
name="create"; fresh; run open; expect_rc 0; expect_out "Opened https://github.com/o/r/pull/101 from agent/demo-t05-create-abc123 into main"
[ "$(branches)" = agent/demo-t05-create-abc123 ] && ok || bad "branch: $(branches)"
[ "$(git -C "$C/origin.git" diff --name-status main agent/demo-t05-create-abc123 | tr '\t' ' ')" = "A agents/demo/t05/agent.yaml
A agents/demo/t05/catalog-info.yaml
A agents/demo/t05/prompt.md" ] && ok || bad "files: $(git -C "$C/origin.git" diff --name-status main agent/demo-t05-create-abc123)"
grep -qx 'head=agent/demo-t05-create-abc123' "$C/pr-fields" && grep -qx 'base=main' "$C/pr-fields" && grep -qx 'title=Create agent demo/t05' "$C/pr-fields" && ok || bad "PR fields: $(cat "$C/pr-fields")"
grep -qF 'requested by `user:default/jdoe`' "$C/pr-body.md" && grep -qF '<!-- agent-pr:agents/demo/t05 -->' "$C/pr-body.md" \
  && grep -qF '| Operation | `create` |' "$C/pr-body.md" && grep -qF '/tree/agent/demo-t05-create-abc123/agents/demo/t05' "$C/pr-body.md" && ok || bad "PR body: $(cat "$C/pr-body.md")"
grep -qF 'GITHUB_TOKEN' "$C/pr-body.md" && bad "github-token note without TOKEN_MODE" || ok
[ "$(git -C "$C/origin.git" log -1 --format='%an <%ae>' agent/demo-t05-create-abc123)" = 'github-actions[bot] <41898282+github-actions[bot]@users.noreply.github.com>' ] && ok || bad "author"
show agent/demo-t05-create-abc123:agents/demo/t05/agent.yaml | grep -qx '  description: Ticket 05 test agent' && ok || bad "agent.yaml"
(cd "$C" && git clone -q -b agent/demo-t05-create-abc123 origin.git check && cd check && "$T/agentspec" catalog-info --check agents/demo/t05 >/dev/null && "$T/agentspec" validate agents/demo/t05/agent.yaml >/dev/null) && ok || bad "the PR's files fail the CI checks"
grep -qx 'pr_url=https://github.com/o/r/pull/101' "$C/output" && ok || bad "no pr_url output"

name="github-token mode notes the CI gap"; fresh; TOKEN_MODE=github-token; run open; expect_rc 0
grep -qF 'GitHub does not start agents-ci' "$C/pr-body.md" && ok || bad "no note"

name="github-token mode, Actions may not open PRs"; fresh; TOKEN_MODE=github-token; touch "$C/no-actions-prs"; run open; expect_rc 1
  expect_out "open the pull request by hand"; expect_out "/compare/main...agent/demo-t05-create-abc123?expand=1"
  [ "$(branches)" = agent/demo-t05-create-abc123 ] && ok || bad "branch not kept: $(branches)"
  grep -qF 'requested by `user:default/jdoe`' "$C/summary.md" && ok || bad "summary lacks the body"
name="app mode, PR refused: branch deleted"; fresh; TOKEN_MODE=app; touch "$C/no-actions-prs"; run open; expect_rc 1
  expect_out "Could not open the pull request; the branch was deleted again"; [ -z "$(branches)" ] && ok || bad "branch left: $(branches)"

name="create of an existing agent"; fresh; IN_AGENT=hello; IN_SPEC_JSON='{"spec":{"description":"x","runtime":"kagent"}}'; run open; expect_rc 1
  expect_out "agent demo/hello already exists"; expect_nothing_opened

name="invalid Agent Spec"; fresh; IN_SPEC_JSON='{"spec":{"description":"x","runtime":"nope","tools":[{"server":"grafana-mcp","allow":["drop_everything"]}]}}'; run open; expect_rc 1
  expect_out "The Agent Spec is invalid (agentspec validate)"; expect_out 'spec.runtime: runtime "nope" is not in the Catalog'
  expect_out 'tool "drop_everything" does not exist on MCP server grafana-mcp'; expect_nothing_opened
  grep -qF 'spec.runtime: runtime' "$C/summary.md" && ok || bad "summary lacks agentspec's messages"

name="spec_json not JSON"; fresh; IN_SPEC_JSON='apiVersion: v1'; run open; expect_rc 1; expect_out "spec_json is not valid JSON"; expect_nothing_opened
name="metadata names another team"; fresh; IN_SPEC_JSON='{"metadata":{"name":"t05","team":"platform"},"spec":{"description":"x","runtime":"kagent"}}'; run open; expect_rc 1
  expect_out 'must match the team folder "demo"'; expect_nothing_opened
name="unregistered team"; fresh; IN_TEAM=nope; IN_SPEC_JSON='{"spec":{"description":"x","runtime":"kagent"}}'; run open; expect_rc 1
  expect_out 'team "nope" is not registered'; expect_nothing_opened

name="an open PR for the agent"; fresh
echo '[{"number":7,"head":{"ref":"agent/demo-t05-create-zzz"},"body":"<!-- agent-pr:agents/demo/t05 -->\nx"},{"number":8,"head":{"ref":"agent/demo-x"},"body":null}]' > "$C/open.json"
run open; expect_rc 1; expect_out "already has an open pull request (#7)"; expect_nothing_opened
name="an open PR for another agent"; fresh
echo '[{"number":7,"head":{"ref":"agent/demo-t05x-create-zzz"},"body":"<!-- agent-pr:agents/demo/t05x -->"}]' > "$C/open.json"
run open; expect_rc 0

# --- dry run --------------------------------------------------------------
name="dry run"; fresh; IN_DRY_RUN=true; run open; expect_rc 0
  expect_out "DRY RUN: nothing is committed, pushed or opened."; expect_out "Branch: agent/demo-t05-create-abc123"
  expect_out "A	agents/demo/t05/agent.yaml"; expect_out "+  description: Ticket 05 test agent"; expect_out "requested by \`user:default/jdoe\`"
  [ -z "$(branches)" ] && ok || bad "dry run pushed"
  grep -q 'api -X POST' "$C/gh.log" && bad "dry run opened a PR" || ok
  [ "$(git -C "$C/work" rev-parse HEAD)" = "$(git -C "$FIX" rev-parse HEAD)" ] && ok || bad "dry run committed"

# --- update ---------------------------------------------------------------
hello_json() { git -C "$FIX" show HEAD:agents/demo/hello/agent.yaml | "$YAMLGET" .; }
name="update"; fresh; IN_OP=update IN_AGENT=hello IN_BASE_SHA=$HELLO_SHA
IN_SPEC_JSON=$(hello_json | jq -c '.spec.limits.monthlyBudgetUsd = 7')
IN_PROMPT=$(git -C "$FIX" show HEAD:agents/demo/hello/prompt.md)
run open; expect_rc 0
d=$(git -C "$C/origin.git" diff -U0 main agent/demo-hello-update-abc123 | grep '^[-+][^-+]')
[ "$d" = "-    monthlyBudgetUsd: 5
+    monthlyBudgetUsd: 7" ] && ok || bad "update diff is not just the budget: $d"
grep -qF "| \`agent.yaml\` when the form was opened | \`$HELLO_SHA\` |" "$C/pr-body.md" && ok || bad "body lacks base_sha"

name="update with a stale base_sha"; fresh; IN_OP=update IN_AGENT=hello IN_BASE_SHA=$(printf '%040d' 0)
IN_SPEC_JSON=$(hello_json); run open; expect_rc 1
  expect_out "The agent changed since you opened the form"; expect_nothing_opened
name="update of a missing agent"; fresh; IN_OP=update IN_AGENT=gone IN_BASE_SHA=$HELLO_SHA; run open; expect_rc 1
  expect_out "agent demo/gone does not exist"; expect_nothing_opened
name="update without base_sha"; fresh; IN_OP=update IN_AGENT=hello; run open; expect_rc 1; expect_out "update needs base_sha"; expect_nothing_opened
name="update that changes nothing"; fresh; IN_OP=update IN_AGENT=hello IN_BASE_SHA=$HELLO_SHA
IN_SPEC_JSON=$(hello_json); IN_PROMPT=$(git -C "$FIX" show HEAD:agents/demo/hello/prompt.md); run open; expect_rc 1
  expect_out "Nothing to change"; expect_nothing_opened

# --- delete ---------------------------------------------------------------
name="delete"; fresh; IN_OP=delete IN_AGENT=hello IN_BASE_SHA=$HELLO_SHA IN_SPEC_JSON='' IN_PROMPT=''; run open; expect_rc 0
[ "$(git -C "$C/origin.git" diff --name-status main agent/demo-hello-delete-abc123 | tr '\t' ' ')" = "D agents/demo/hello/agent.yaml
D agents/demo/hello/catalog-info.yaml
D agents/demo/hello/prompt.md" ] && ok || bad "delete files"
grep -qF '/tree/main/agents/demo/hello' "$C/pr-body.md" && grep -qx 'title=Delete agent demo/hello' "$C/pr-fields" && ok || bad "delete body/title"
name="delete with a stale base_sha"; fresh; IN_OP=delete IN_AGENT=hello IN_BASE_SHA=$(printf '%040d' 1); run open; expect_rc 1
  expect_out "The agent changed since you opened the form"; expect_nothing_opened
name="delete of a missing agent"; fresh; IN_OP=delete IN_AGENT=gone IN_BASE_SHA=$HELLO_SHA; run open; expect_rc 1; expect_out "does not exist"; expect_nothing_opened

echo
echo "agent-pr tests: $pass passed, $fail failed"
[ "$fail" = 0 ]
