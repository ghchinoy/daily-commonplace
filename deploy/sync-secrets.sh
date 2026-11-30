#!/usr/bin/env bash
set -euo pipefail
# Never allow xtrace to leak secret values to logs.
set +x

# Idempotently create or reuse Google Secret Manager secrets from local .env.
# Compares SHA-256 hashes in memory so unchanged secrets are reused without
# creating redundant versions, and never prints secret values.
#
# Usage:
#   GCP_PROJECT=your-gcp-project ./deploy/sync-secrets.sh
#
# Required environment variables:
#   GCP_PROJECT      - Google Cloud project ID (falls back to active gcloud config)
#
# Optional environment variables:
#   ENV_FILE         - Path to local .env file (default: .env)
#   MAILER_PROVIDER  - "smtp" (default) or "resend"
#   GEMINI_AUTH      - "vertex" (default, no API key secret) or "api-key"

GCP_PROJECT="${GCP_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}"
: "${GCP_PROJECT:?Set GCP_PROJECT to your Google Cloud project ID}"
ENV_FILE="${ENV_FILE:-.env}"
MAILER_PROVIDER="${MAILER_PROVIDER:-smtp}"
GEMINI_AUTH="${GEMINI_AUTH:-vertex}"

if [[ ! -f "${ENV_FILE}" ]]; then
  echo "Error: ${ENV_FILE} not found. Create it from .env.example first." >&2
  exit 1
fi

read_env_value() {
  local target_key="$1"
  local line key val
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line#"${line%%[![:space:]]*}"}"
    line="${line%"${line##*[![:space:]]}"}"
    [[ -z "${line}" || "${line}" == \#* ]] && continue
    line="${line#export }"
    [[ "${line}" != *=* ]] && continue
    key="${line%%=*}"
    val="${line#*=}"
    key="${key#"${key%%[![:space:]]*}"}"
    key="${key%"${key##*[![:space:]]}"}"
    if [[ "${key}" == "${target_key}" ]]; then
      val="${val#"${val%%[![:space:]]*}"}"
      val="${val%"${val##*[![:space:]]}"}"
      if [[ ( "${val}" == \"*\" && "${val}" == *\" ) || ( "${val}" == \'*\' && "${val}" == *\' ) ]]; then
        val="${val:1:${#val}-2}"
      fi
      printf '%s' "${val}"
      return 0
    fi
  done < "${ENV_FILE}"
  return 1
}

sha256_of() {
  printf '%s' "$1" | shasum -a 256 | awk '{print $1}'
}

sync_secret() {
  local env_key="$1"
  local secret_name="$2"
  local val=""

  # Prefer an explicitly exported environment variable; fall back to ENV_FILE.
  if [[ -n "${!env_key:-}" ]]; then
    val="${!env_key}"
  else
    val="$(read_env_value "${env_key}" || true)"
  fi

  if [[ -z "${val}" ]]; then
    echo "Error: ${env_key} is empty in environment and ${ENV_FILE} (required for secret ${secret_name})." >&2
    exit 1
  fi

  if ! gcloud secrets describe "${secret_name}" --project="${GCP_PROJECT}" >/dev/null 2>&1; then
    echo "==> Creating secret ${secret_name} in ${GCP_PROJECT}..."
    gcloud secrets create "${secret_name}" \
      --project="${GCP_PROJECT}" \
      --replication-policy="automatic" >/dev/null
    printf '%s' "${val}" | gcloud secrets versions add "${secret_name}" \
      --project="${GCP_PROJECT}" \
      --data-file=- >/dev/null
    echo "    created and added version 1"
    return 0
  fi

  local local_hash remote_val remote_hash
  local_hash="$(sha256_of "${val}")"
  remote_val="$(gcloud secrets versions access latest --secret="${secret_name}" --project="${GCP_PROJECT}" 2>/dev/null || true)"
  remote_hash="$(sha256_of "${remote_val}")"

  if [[ -n "${remote_val}" && "${local_hash}" == "${remote_hash}" ]]; then
    echo "==> Secret ${secret_name}: reusing existing latest version (unchanged)"
  else
    echo "==> Secret ${secret_name}: value changed; adding new version..."
    printf '%s' "${val}" | gcloud secrets versions add "${secret_name}" \
      --project="${GCP_PROJECT}" \
      --data-file=- >/dev/null
    echo "    added new version"
  fi
}

echo "==> Ensuring Secret Manager API is enabled on ${GCP_PROJECT}..."
gcloud services enable secretmanager.googleapis.com --project="${GCP_PROJECT}" >/dev/null

sync_secret "NASA_API_KEY" "commonplace-nasa-api-key"

case "${GEMINI_AUTH}" in
  vertex)
    echo "==> GEMINI_AUTH=vertex: skipping commonplace-gemini-api-key (using Vertex AI ADC)"
    ;;
  api-key)
    sync_secret "GEMINI_API_KEY" "commonplace-gemini-api-key"
    ;;
  *)
    echo "Error: unsupported GEMINI_AUTH=${GEMINI_AUTH} (expected 'vertex' or 'api-key')" >&2
    exit 1
    ;;
esac

case "${MAILER_PROVIDER}" in
  smtp)
    sync_secret "SMTP_USERNAME" "commonplace-smtp-username"
    sync_secret "SMTP_PASSWORD" "commonplace-smtp-password"
    ;;
  resend)
    sync_secret "RESEND_API_KEY" "commonplace-resend-api-key"
    ;;
  *)
    echo "Error: unsupported MAILER_PROVIDER=${MAILER_PROVIDER} (expected 'smtp' or 'resend')" >&2
    exit 1
    ;;
esac

echo "==> Secret sync complete for ${GCP_PROJECT}."
