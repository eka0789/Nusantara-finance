#!/bin/sh
# Applies the generated Hasura metadata project to a running Hasura instance.
#
# Required environment:
#   HASURA_GRAPHQL_ENDPOINT      e.g. http://hasura:8080
#   HASURA_GRAPHQL_ADMIN_SECRET  Hasura admin secret (never written to disk)
#   HASURA_API_BASE_URL          base URL Hasura uses to reach the Go API,
#                                e.g. http://api:8080 (pod/service DNS in K8s)
# Optional:
#   HASURA_PROJECT_DIR           defaults to /hasura-project
set -eu

: "${HASURA_GRAPHQL_ENDPOINT:?HASURA_GRAPHQL_ENDPOINT is required}"
: "${HASURA_GRAPHQL_ADMIN_SECRET:?HASURA_GRAPHQL_ADMIN_SECRET is required}"
: "${HASURA_API_BASE_URL:?HASURA_API_BASE_URL is required}"

SRC="${HASURA_PROJECT_DIR:-/hasura-project}"
TARGET="/tmp/hasura-project"

rm -rf "$TARGET"
mkdir -p "$TARGET"
cp -R "$SRC"/. "$TARGET"/

# Render the API base URL placeholder in Actions and Event Trigger metadata.
# The admin secret and webhook secrets are never rendered: they are referenced
# through value_from_env / CLI environment variables on the Hasura server.
files="$(grep -rl '__HASURA_API_BASE_URL__' "$TARGET/metadata" || true)"
if [ -n "$files" ]; then
  printf '%s\n' "$files" | while IFS= read -r file; do
    [ -n "$file" ] || continue
    sed -i "s|__HASURA_API_BASE_URL__|${HASURA_API_BASE_URL}|g" "$file"
  done
fi

echo "Applying Hasura metadata to ${HASURA_GRAPHQL_ENDPOINT} (API base ${HASURA_API_BASE_URL})..."
attempt=1
max_attempts="${HASURA_METADATA_APPLY_ATTEMPTS:-15}"
while :; do
  if hasura-cli metadata apply --skip-update-check --project "$TARGET"; then
    break
  fi
  if [ "$attempt" -ge "$max_attempts" ]; then
    echo "Hasura metadata apply failed after ${attempt} attempt(s)." >&2
    exit 1
  fi
  echo "Hasura not ready or metadata apply failed (attempt ${attempt}/${max_attempts}); retrying in 3s..."
  attempt=$((attempt + 1))
  sleep 3
done
# Make sure the running instance serves the metadata that was just applied.
hasura-cli metadata reload --skip-update-check --project "$TARGET" || true
echo "Hasura metadata applied and reloaded."
