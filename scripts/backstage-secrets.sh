#!/usr/bin/env bash
# Generates Backstage's own secrets straight into OpenBao, without printing
# them (runbook: docs/runbooks/backstage.md "Secrets"):
#
#   scripts/backstage-secrets.sh            # create what is missing, keep the rest
#   scripts/backstage-secrets.sh --rotate   # new values for every path below
#
#   secret/platform/backstage/auth      sessionSecret       (OIDC login session cookie)
#   secret/platform/backstage/oidc      clientSecret        (Keycloak client `backstage`)
#   secret/platform/backstage/postgres  password            (role `backstage`)
#                                       superuserPassword   (role `postgres`, the
#                                                            dedicated instance only)
#
# The Keycloak client secret is needed on BOTH sides: OpenBao (read by
# Backstage through ESO) and Keycloak, where keycloak-config-cli takes it from
# key BACKSTAGE_CLIENT_SECRET of Secret keycloak/keycloak-realm-secrets when it
# applies deploy/keycloak/realm-platform.yaml. So the value is generated here,
# locally, held in a shell variable and handed to both on stdin; it is never
# a process argument and never printed.
#
# Not here, because a human creates them: platform/backstage/github-app
# (scripts/backstage-github-app-wizard.sh), platform/backstage/ghcr-pull
# (scripts/backstage-ghcr-pull.sh), platform/backstage/argocd
# (scripts/backstage-argocd-token.sh, after the Argo CD account exists).
#
# After --rotate: re-run the realm apply (docs/runbooks/backstage.md) so
# Keycloak has the new client secret, and restart Backstage and its Postgres.
# Rotating the Postgres passwords on a database that already exists also
# needs ALTER ROLE (the runbook has the commands); initdb only reads them once.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source-path=SCRIPTDIR source=lib/openbao.sh
. "${SCRIPT_DIR}/lib/openbao.sh"

ROTATE=false
[ "${1:-}" = "--rotate" ] && ROTATE=true

# 32 random bytes, URL-safe base64 without padding: no quoting surprises in
# Keycloak's variable substitution, Postgres or a YAML value.
gen() { openssl rand -base64 48 | tr -d '\n=' | tr '+/' '-_' | cut -c1-43; }

SESSION_SECRET="$(gen)"
OIDC_SECRET="$(gen)"
PG_PASSWORD="$(gen)"
PG_SUPERUSER_PASSWORD="$(gen)"

read_root_token ROOT_TOKEN
# The in-pod script reports per path: "created", "kept" or "rotated". For
# oidc it also prints exactly one line "OIDC=written" when it stored the
# freshly generated value, so we know whether Keycloak needs the same one.
RESULT="$({
  admin_prelude
  cat <<SCRIPT
ROTATE=${ROTATE}
put_if_missing() {  # put_if_missing PATH  (stdin: JSON object)
  if [ "\$ROTATE" != true ] && bao kv get -mount=secret "\$1" >/dev/null 2>&1; then
    cat >/dev/null
    echo "kept    secret/\$1"
    return 1
  fi
  bao kv put -mount=secret "\$1" - >/dev/null
  echo "written secret/\$1"
}
printf '{"sessionSecret":"%s"}' "\$SESSION_SECRET" | put_if_missing platform/backstage/auth || true
if printf '{"clientSecret":"%s"}' "\$OIDC_SECRET" | put_if_missing platform/backstage/oidc; then
  echo OIDC=written
fi
printf '{"password":"%s","superuserPassword":"%s"}' "\$PG_PASSWORD" "\$PG_SUPERUSER_PASSWORD" \
  | put_if_missing platform/backstage/postgres || true
unset SESSION_SECRET OIDC_SECRET PG_PASSWORD PG_SUPERUSER_PASSWORD
SCRIPT
} | bao_in_pod ROOT_TOKEN SESSION_SECRET OIDC_SECRET PG_PASSWORD PG_SUPERUSER_PASSWORD)"
unset ROOT_TOKEN SESSION_SECRET PG_PASSWORD PG_SUPERUSER_PASSWORD
printf '%s\n' "${RESULT}" | grep -v '^OIDC='

# Keycloak's side of the client secret. Only when OpenBao took the value we
# just generated; if OpenBao kept an older one, Keycloak already has it (or
# the operator rotates both with --rotate).
if printf '%s\n' "${RESULT}" | grep -qx 'OIDC=written'; then
  printf '{"data":{"BACKSTAGE_CLIENT_SECRET":"%s"}}' "$(printf '%s' "${OIDC_SECRET}" | base64 | tr -d '\n')" \
    | kubectl -n keycloak patch secret keycloak-realm-secrets --type merge --patch-file /dev/stdin >/dev/null
  echo "written keycloak/keycloak-realm-secrets key BACKSTAGE_CLIENT_SECRET"
  echo "NEXT: apply the realm so Keycloak has it: scripts/backstage-realm-apply.sh"
else
  kubectl -n keycloak get secret keycloak-realm-secrets -o json \
    | jq -e '.data.BACKSTAGE_CLIENT_SECRET' >/dev/null \
    || die "OpenBao has platform/backstage/oidc but keycloak-realm-secrets lacks BACKSTAGE_CLIENT_SECRET; re-run with --rotate"
  echo "kept    keycloak/keycloak-realm-secrets key BACKSTAGE_CLIENT_SECRET"
fi
unset OIDC_SECRET
