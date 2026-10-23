#!/usr/bin/env bash
# Creates the Agent Factory's cluster Secrets from the operator's environment
# (see scripts/lib/factory-env.sh for the variables and the env file). Run it
# yourself, from your own shell: secrets never pass through chat or git.
#
# Rerunnable. Secrets built from your environment are re-applied on every run,
# so editing the env file and re-running rotates them. The push-signing key is
# generated here once and then left alone: rotating it invalidates callbacks
# in flight, so delete the Secret first if you mean to.
#
# Values are handed to kubectl as files in a private temp dir, never as
# arguments, so they do not show up in the process table.
#
# Exits non-zero if any Secret was skipped for a missing variable, after
# creating the rest; re-run once you have the missing values (e.g. the GitHub
# App from ticket 02).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/factory-env.sh
. "${SCRIPT_DIR}/lib/factory-env.sh"

load_factory_env
ensure_factory_namespaces

umask 077
TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT

missing=()

# apply_secret NAMESPACE NAME KEY=SRC...
# SRC is an environment variable name, or @VAR for "the file whose path is
# in VAR". Skips the whole Secret if any source is unset.
apply_secret() {
  local namespace="$1" name="$2" spec key src var path
  shift 2
  local args=() dir="${TMP}/${namespace}-${name}"
  mkdir -p "${dir}"
  for spec in "$@"; do
    key="${spec%%=*}"
    src="${spec#*=}"
    var="${src#@}"
    if [ -z "${!var:-}" ]; then
      missing+=("${namespace}/${name} (needs ${var})")
      return 0
    fi
    if [ "${src}" != "${var}" ]; then
      path="${!var/#\~/${HOME}}"
      if [ ! -f "${path}" ]; then
        missing+=("${namespace}/${name} (${var}=${path} not found)")
        return 0
      fi
      cp "${path}" "${dir}/${key}"
    else
      printf '%s' "${!var}" > "${dir}/${key}"
    fi
    args+=("--from-file=${key}=${dir}/${key}")
  done
  kubectl -n "${namespace}" create secret generic "${name}" "${args[@]}" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  echo "applied ${namespace}/${name}"
}

# The OpenAI key, for the Coder's egress credential injection (ticket 06).
# install-kagent.sh separately hands the same key to `kagent install`, whose
# chart owns the kagent-openai Secret behind the default ModelConfig.
apply_secret kagent factory-openai OPENAI_API_KEY=OPENAI_API_KEY

# S3 for Snapshots (Substrate's object-store plugins read it in ate-system)
# and for Run Artifacts (the Dispatcher, in factory). Static keys for the IAM
# user restricted to factory-local/ (ADR 0009).
for ns in ate-system factory; do
  apply_secret "${ns}" factory-s3 \
    AWS_REGION=FACTORY_S3_REGION \
    AWS_ACCESS_KEY_ID=FACTORY_S3_ACCESS_KEY_ID \
    AWS_SECRET_ACCESS_KEY=FACTORY_S3_SECRET_ACCESS_KEY \
    S3_BUCKET=FACTORY_S3_BUCKET
done

# The Dispatcher's GitHub App: the only identity that writes to GitHub
# (ADR 0003).
apply_secret factory factory-github-app \
  app-id=FACTORY_GITHUB_APP_ID \
  private-key.pem=@FACTORY_GITHUB_APP_PRIVATE_KEY_FILE

# The Coder's read-only token (fine-grained, Contents read, the two factory
# repos only; ADR 0003's phase 1 note says why it is not a machine user's).
# kagent's egress gateway injects it into the Coder's git requests, so it
# lives next to the Coder, never inside the sandbox.
# git over HTTPS rejects "Bearer"; the egress policy sends
# "Basic " + base64("x-access-token:<token>"), so keep that form ready (ticket 06).
if [ -n "${FACTORY_GITHUB_READ_TOKEN:-}" ]; then
  FACTORY_GITHUB_READ_BASIC="$(printf 'x-access-token:%s' "${FACTORY_GITHUB_READ_TOKEN}" | base64 | tr -d '\n')"
fi
apply_secret kagent factory-github-read token=FACTORY_GITHUB_READ_TOKEN \
  git-basic=FACTORY_GITHUB_READ_BASIC

# Push-callback signing key: an unencrypted PKCS#8 Ed25519 key, the format
# kagent's controller.push.signing.secretName expects. Generated, not supplied.
if kubectl -n kagent get secret kagent-push-signing >/dev/null 2>&1; then
  echo "kagent/kagent-push-signing exists, leaving it alone"
else
  openssl genpkey -algorithm ed25519 -out "${TMP}/private-key.pem"
  kubectl -n kagent create secret generic kagent-push-signing \
    --from-file=private-key.pem="${TMP}/private-key.pem" >/dev/null
  echo "created kagent/kagent-push-signing"
fi

if [ "${#missing[@]}" -gt 0 ]; then
  echo
  echo "Skipped, set these and re-run:" >&2
  printf '  %s\n' "${missing[@]}" >&2
  exit 1
fi
echo "all factory Secrets present"
