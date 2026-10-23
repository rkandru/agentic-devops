#!/usr/bin/env bash
# Move the factory's S3 bucket to another region (ticket 06: Snapshot persist
# from the homelab to ap-southeast-2 was 11-20s and sometimes passed the 30s
# suspend deadline). Run with YOUR AWS credentials, not the factory's.
#
#   ./scripts/factory-s3-move.sh <new-bucket> [region]    (default ap-south-1)
#
# Creates the bucket (public access blocked), points the factory IAM policy at
# it as a new default policy version (the old version stays for rollback), and
# applies the lifecycle rules. Snapshots are disposable, so nothing is copied.
# Afterwards: set FACTORY_S3_BUCKET and FACTORY_S3_REGION in the factory env
# file, then run factory-secrets.sh and install-kagent.sh.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
DEPLOY="${SCRIPT_DIR}/../deploy/kagent-install"
bucket="${1:?usage: $0 <new-bucket> [region]}"
region="${2:-ap-south-1}"
policy_arn="${FACTORY_IAM_POLICY_ARN:-arn:aws:iam::417392594900:policy/agnetic-factory-s3}"

aws s3api create-bucket --bucket "${bucket}" --region "${region}" \
  --create-bucket-configuration "LocationConstraint=${region}"
aws s3api put-public-access-block --bucket "${bucket}" --public-access-block-configuration \
  BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
doc="$(mktemp)"; trap 'rm -f "${doc}"' EXIT
sed "s/BUCKET/${bucket}/g" "${DEPLOY}/iam-policy.json" > "${doc}"
aws iam create-policy-version --policy-arn "${policy_arn}" \
  --policy-document "file://${doc}" --set-as-default >/dev/null
echo "policy ${policy_arn} now allows s3://${bucket}"
FACTORY_S3_BUCKET="${bucket}" FACTORY_ENV_FILE=/dev/null "${SCRIPT_DIR}/factory-s3-setup.sh" | head -5
