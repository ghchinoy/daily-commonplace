#!/usr/bin/env bash
set -euo pipefail
set +x

# Deploy "The Daily Commonplace" as a least-privilege Cloud Run Job triggered
# daily by Cloud Scheduler.
#
# Required environment variables:
#   GCP_PROJECT      - Google Cloud project ID (falls back to active gcloud config)
#   EMAIL_TO         - read from env or non-secret EMAIL_TO in .env
#
# Defaults:
#   GCP_REGION       - us-central1
#   JOB_NAME         - daily-commonplace
#   SCHEDULER_CRON   - "0 7 * * *" (7:00 AM daily)
#   TIMEZONE         - America/Denver
#   MAILER_PROVIDER  - smtp (or "resend")
#   GEMINI_AUTH      - vertex (Vertex AI ADC; or "api-key")
#   VERTEX_LOCATION  - global
#   GEMINI_MODEL     - read from env or .env (default: gemini-4-hydrogen)
#   EMAIL_FROM       - read from env or non-secret EMAIL_FROM in .env
#   SMTP_HOST        - smtp.gmail.com
#   SMTP_PORT        - 587

GCP_PROJECT="${GCP_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}"
: "${GCP_PROJECT:?Set GCP_PROJECT to your Google Cloud project ID}"
GCP_REGION="${GCP_REGION:-us-central1}"
JOB_NAME="${JOB_NAME:-daily-commonplace}"
SCHEDULER_NAME="${JOB_NAME}-daily"
SCHEDULER_CRON="${SCHEDULER_CRON:-0 7 * * *}"
TIMEZONE="${TIMEZONE:-America/Denver}"
MAILER_PROVIDER="${MAILER_PROVIDER:-smtp}"
GEMINI_AUTH="${GEMINI_AUTH:-vertex}"
VERTEX_LOCATION="${VERTEX_LOCATION:-global}"
NEWSLETTER_TITLE="${NEWSLETTER_TITLE:-The Daily Commonplace}"
SMTP_HOST="${SMTP_HOST:-smtp.gmail.com}"
SMTP_PORT="${SMTP_PORT:-587}"
ENV_FILE="${ENV_FILE:-.env}"

read_non_secret_env() {
  local target_key="$1"
  [[ -f "${ENV_FILE}" ]] || return 1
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

EMAIL_TO="${EMAIL_TO:-$(read_non_secret_env EMAIL_TO || true)}"
EMAIL_FROM="${EMAIL_FROM:-$(read_non_secret_env EMAIL_FROM || echo "The Daily Commonplace <onboarding@resend.dev>")}"
GEMINI_MODEL="${GEMINI_MODEL:-$(read_non_secret_env GEMINI_MODEL || echo "gemini-4-hydrogen")}"
: "${EMAIL_TO:?Set EMAIL_TO in your environment or .env}"

SA_ID="${JOB_NAME}-job"
SA_EMAIL="${SA_ID}@${GCP_PROJECT}.iam.gserviceaccount.com"
REPO_NAME="commonplace"
IMAGE_URI="${GCP_REGION}-docker.pkg.dev/${GCP_PROJECT}/${REPO_NAME}/${JOB_NAME}:latest"

echo "==> Project:  ${GCP_PROJECT} (${GCP_REGION})"
echo "==> Job:      ${JOB_NAME} (${SCHEDULER_CRON} ${TIMEZONE})"
echo "==> Mailer:   ${MAILER_PROVIDER} -> ${EMAIL_TO}"
echo "==> Gemini:   ${GEMINI_AUTH} (${GEMINI_MODEL})"
echo "==> Identity: ${SA_EMAIL}"

echo "==> Ensuring required APIs are enabled..."
gcloud services enable \
  run.googleapis.com \
  cloudbuild.googleapis.com \
  artifactregistry.googleapis.com \
  cloudscheduler.googleapis.com \
  secretmanager.googleapis.com \
  aiplatform.googleapis.com \
  --project="${GCP_PROJECT}" >/dev/null

echo "==> Ensuring dedicated least-privilege service account exists..."
if ! gcloud iam service-accounts describe "${SA_EMAIL}" --project="${GCP_PROJECT}" >/dev/null 2>&1; then
  gcloud iam service-accounts create "${SA_ID}" \
    --project="${GCP_PROJECT}" \
    --display-name="The Daily Commonplace Cloud Run Job"
fi

# Build env vars, secret mounts, and per-secret IAM bindings.
ENV_VARS="NEWSLETTER_TITLE=${NEWSLETTER_TITLE},NEWSLETTER_TIMEZONE=${TIMEZONE},GEMINI_MODEL=${GEMINI_MODEL},EMAIL_FROM=${EMAIL_FROM},EMAIL_TO=${EMAIL_TO},MAILER_PROVIDER=${MAILER_PROVIDER}"
SECRETS="NASA_API_KEY=commonplace-nasa-api-key:latest"
SECRET_NAMES=("commonplace-nasa-api-key")

case "${GEMINI_AUTH}" in
  vertex)
    ENV_VARS="${ENV_VARS},GOOGLE_CLOUD_PROJECT=${GCP_PROJECT},GOOGLE_CLOUD_LOCATION=${VERTEX_LOCATION}"
    echo "==> Granting roles/aiplatform.user to ${SA_EMAIL}..."
    gcloud projects add-iam-policy-binding "${GCP_PROJECT}" \
      --member="serviceAccount:${SA_EMAIL}" \
      --role="roles/aiplatform.user" \
      --condition=None >/dev/null
    ;;
  api-key)
    SECRETS="${SECRETS},GEMINI_API_KEY=commonplace-gemini-api-key:latest"
    SECRET_NAMES+=("commonplace-gemini-api-key")
    ;;
  *)
    echo "Error: unsupported GEMINI_AUTH=${GEMINI_AUTH}" >&2
    exit 1
    ;;
esac

case "${MAILER_PROVIDER}" in
  smtp)
    ENV_VARS="${ENV_VARS},SMTP_HOST=${SMTP_HOST},SMTP_PORT=${SMTP_PORT}"
    SECRETS="${SECRETS},SMTP_USERNAME=commonplace-smtp-username:latest,SMTP_PASSWORD=commonplace-smtp-password:latest"
    SECRET_NAMES+=("commonplace-smtp-username" "commonplace-smtp-password")
    ;;
  resend)
    SECRETS="${SECRETS},RESEND_API_KEY=commonplace-resend-api-key:latest"
    SECRET_NAMES+=("commonplace-resend-api-key")
    ;;
  *)
    echo "Error: unsupported MAILER_PROVIDER=${MAILER_PROVIDER}" >&2
    exit 1
    ;;
esac

echo "==> Granting per-secret Secret Manager access to ${SA_EMAIL}..."
for secret_name in "${SECRET_NAMES[@]}"; do
  gcloud secrets add-iam-policy-binding "${secret_name}" \
    --project="${GCP_PROJECT}" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/secretmanager.secretAccessor" >/dev/null
done

echo "==> Ensuring Artifact Registry repository exists..."
gcloud artifacts repositories describe "${REPO_NAME}" \
  --project="${GCP_PROJECT}" \
  --location="${GCP_REGION}" >/dev/null 2>&1 || \
gcloud artifacts repositories create "${REPO_NAME}" \
  --project="${GCP_PROJECT}" \
  --location="${GCP_REGION}" \
  --repository-format=docker \
  --description="The Daily Commonplace container images"

echo "==> Building container image via Cloud Build: ${IMAGE_URI}"
gcloud builds submit \
  --project="${GCP_PROJECT}" \
  --tag="${IMAGE_URI}" \
  .

echo "==> Deploying Cloud Run Job: ${JOB_NAME}"
gcloud run jobs deploy "${JOB_NAME}" \
  --project="${GCP_PROJECT}" \
  --region="${GCP_REGION}" \
  --image="${IMAGE_URI}" \
  --service-account="${SA_EMAIL}" \
  --args="job" \
  --max-retries=2 \
  --task-timeout=180s \
  --set-env-vars="${ENV_VARS}" \
  --set-secrets="${SECRETS}"

echo "==> Granting scoped roles/run.invoker on job ${JOB_NAME} to ${SA_EMAIL}..."
gcloud run jobs add-iam-policy-binding "${JOB_NAME}" \
  --project="${GCP_PROJECT}" \
  --region="${GCP_REGION}" \
  --member="serviceAccount:${SA_EMAIL}" \
  --role="roles/run.invoker" >/dev/null

RUN_URI="https://${GCP_REGION}-run.googleapis.com/apis/run.googleapis.com/v1/namespaces/${GCP_PROJECT}/jobs/${JOB_NAME}:run"

echo "==> Configuring Cloud Scheduler (${SCHEDULER_CRON} ${TIMEZONE})..."
if gcloud scheduler jobs describe "${SCHEDULER_NAME}" --project="${GCP_PROJECT}" --location="${GCP_REGION}" >/dev/null 2>&1; then
  gcloud scheduler jobs update http "${SCHEDULER_NAME}" \
    --project="${GCP_PROJECT}" \
    --location="${GCP_REGION}" \
    --schedule="${SCHEDULER_CRON}" \
    --time-zone="${TIMEZONE}" \
    --uri="${RUN_URI}" \
    --http-method=POST \
    --oauth-service-account-email="${SA_EMAIL}"
else
  gcloud scheduler jobs create http "${SCHEDULER_NAME}" \
    --project="${GCP_PROJECT}" \
    --location="${GCP_REGION}" \
    --schedule="${SCHEDULER_CRON}" \
    --time-zone="${TIMEZONE}" \
    --uri="${RUN_URI}" \
    --http-method=POST \
    --oauth-service-account-email="${SA_EMAIL}"
fi

echo "==> Done! Run a test execution anytime with:"
echo "    make run-job"
