# shellcheck shell=bash
# Shared by the factory scripts (factory-secrets.sh, install-kagent.sh,
# factory-s3-setup.sh). Source it; it defines functions only.
#
# Every factory credential comes from the operator's own environment, or from
# an env file the operator writes outside any repo:
#   FACTORY_ENV_FILE (default ~/.secrets/factory.env), shell syntax:
#
#     OPENAI_API_KEY=sk-...                    # dedicated project, hard spend limit
#     FACTORY_S3_BUCKET=my-bucket
#     FACTORY_S3_REGION=eu-west-2
#     FACTORY_S3_ACCESS_KEY_ID=AKIA...         # IAM user limited to factory-local/
#     FACTORY_S3_SECRET_ACCESS_KEY=...
#     FACTORY_GITHUB_APP_ID=123456             # the Dispatcher's identity (ticket 02)
#     FACTORY_GITHUB_APP_PRIVATE_KEY_FILE=~/.secrets/factory-app.pem
#     FACTORY_GITHUB_READ_TOKEN=github_pat_... # fine-grained, Contents read only
#
# scripts/factory-github-wizard.sh writes the three GitHub values for you.
#
# Values in the file override the same names already in the environment.

# load_factory_env — export everything FACTORY_ENV_FILE assigns, if it exists.
load_factory_env() {
  local file="${FACTORY_ENV_FILE:-${HOME}/.secrets/factory.env}"
  [ -f "${file}" ] || return 0
  case "$(stat -f '%Lp' "${file}" 2>/dev/null || stat -c '%a' "${file}")" in
    600|400) ;;
    *) echo "WARNING: ${file} is readable by others; chmod 600 it." >&2 ;;
  esac
  set -a
  # shellcheck source=/dev/null
  . "${file}"
  set +a
}

# ensure_factory_namespaces — create the namespaces the factory and kagent
# use, with the Pod Security level each needs.
#
# Talos enforces `baseline` cluster-wide, and two of these cannot meet it:
#   ate-system  atelet mounts hostPath volumes (/var/lib/ate, /dev, kubelet
#               plugin dirs) to run sandboxes on the node
#   kagent      the Substrate WorkerPool's pods host the gVisor sandboxes
# The Coder's isolation comes from gVisor and the EgressPolicy, not from Pod
# Security on the pod that hosts it.
ensure_factory_namespaces() {
  local entry ns level
  for entry in kagent:privileged ate-system:privileged factory:restricted; do
    ns="${entry%%:*}"
    level="${entry#*:}"
    kubectl get namespace "${ns}" >/dev/null 2>&1 || kubectl create namespace "${ns}" >/dev/null
    kubectl label namespace "${ns}" --overwrite \
      "pod-security.kubernetes.io/enforce=${level}" >/dev/null
  done
}
