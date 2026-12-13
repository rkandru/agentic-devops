#!/bin/sh
# Container entrypoint: the fixed config files, then the optional ones whose
# secrets are present. A missing GitHub App therefore means "no GitHub
# integration", not a crash loop; once its secret exists, a restart picks it
# up (the wizard script restarts the Deployment).
set -eu
set -- --config app-config.yaml --config app-config.production.yaml
if [ -n "${GITHUB_APP_ID:-}" ]; then
  set -- "$@" --config app-config.github-app.yaml
else
  echo '{"level":"warn","message":"GITHUB_APP_ID unset: starting without the GitHub integration and agent discovery","service":"backstage"}'
fi
for f in ${BACKSTAGE_EXTRA_CONFIG:-}; do
  set -- "$@" --config "$f"
done
exec node packages/backend "$@"
