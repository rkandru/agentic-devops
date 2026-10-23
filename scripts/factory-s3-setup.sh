#!/usr/bin/env bash
# Applies the factory's S3 lifecycle rules to FACTORY_S3_BUCKET, and prints the
# IAM policy for the factory's own S3 user. Rerunnable.
#
#   AWS_PROFILE=<an admin profile> ./scripts/factory-s3-setup.sh
#
# Run it with YOUR AWS credentials, not the factory's: the factory user is
# limited to objects under factory-local/ and cannot change bucket settings.
#
#   factory-local/substrate/  Snapshots, disposable    expire after 14 days
#   factory-local/runs/       Run Artifacts, the audit  expire after 180 days
#
# The bucket's other lifecycle rules are kept. Ours are matched by ID and
# replaced, so re-running never duplicates them.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
DEPLOY="${SCRIPT_DIR}/../deploy/kagent-install"
# shellcheck source-path=SCRIPTDIR source=lib/factory-env.sh
. "${SCRIPT_DIR}/lib/factory-env.sh"

command -v aws >/dev/null || { echo "ERROR: aws CLI not found in PATH" >&2; exit 1; }
load_factory_env
BUCKET="${FACTORY_S3_BUCKET:?set FACTORY_S3_BUCKET (environment or env file)}"
# The factory's own keys are FACTORY_S3_*, which the aws CLI never reads, so
# this runs as whoever your AWS_PROFILE / AWS_* variables say.

# Only "this bucket has no lifecycle configuration" means no rules. Any other
# error (credentials, network) must stop us: the put below replaces the whole
# configuration, so guessing "empty" would delete the bucket's other rules.
errors="$(mktemp)"
trap 'rm -f "${errors}"' EXIT
if ! existing="$(aws s3api get-bucket-lifecycle-configuration --bucket "${BUCKET}" 2>"${errors}")"; then
  if grep -q NoSuchLifecycleConfiguration "${errors}"; then
    existing='{"Rules": []}'
  else
    cat "${errors}" >&2
    exit 1
  fi
fi
merged="$(python3 - "${DEPLOY}/s3-lifecycle.json" "${existing}" <<'EOF'
import json, sys
ours = json.load(open(sys.argv[1]))["Rules"]
theirs = json.loads(sys.argv[2]).get("Rules", [])
ids = {rule["ID"] for rule in ours}
print(json.dumps({"Rules": [r for r in theirs if r.get("ID") not in ids] + ours}))
EOF
)"
aws s3api put-bucket-lifecycle-configuration --bucket "${BUCKET}" \
  --lifecycle-configuration "${merged}" >/dev/null
echo "lifecycle rules applied to s3://${BUCKET}:"
# shellcheck disable=SC2016 # backticks are a JMESPath literal, not a subshell
aws s3api get-bucket-lifecycle-configuration --bucket "${BUCKET}" \
  --query 'Rules[?starts_with(ID, `factory-local-`)].[ID, Filter.Prefix, Expiration.Days]' --output text

echo
echo "IAM policy for the factory's S3 user (attach it to that user, and nothing else):"
sed "s/BUCKET/${BUCKET}/g" "${DEPLOY}/iam-policy.json"
