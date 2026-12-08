#!/usr/bin/env bash
# One-time GCP infra bootstrap. Idempotent: every create is guarded by a describe.
# Production (the defaults below):  bash deploy/gcp-bootstrap.sh
# Staging, a second VM in the same project that shares the registry, secrets,
# service accounts and firewall rules production already has:
#   VM_NAME=planner-staging-vm STATIC_IP_NAME=planner-staging-ip \
#     DOMAIN=geo-staging.offerbee.ai ENV_FILE=deploy/env.staging \
#     bash deploy/gcp-bootstrap.sh
# ENV_FILE is the instance's committed env file. A secret it redirects with
# SECRET_SOURCE_<NAME>=<secret> is created here but never given a value: the
# summary lists the ones the first deploy still needs.
set -euo pipefail

PROJECT_ID="${PROJECT_ID:-offerbee-planner}"
DOMAIN="${DOMAIN:-geo.offerbee.ai}"
REGION="us-west1"
ZONE="us-west1-a"
VM_NAME="${VM_NAME:-planner-vm}"
AR_REPO="planner"
RUNTIME_SA_NAME="planner-vm-sa"
DEPLOYER_SA_NAME="github-deployer"
WIF_POOL="github"
WIF_PROVIDER="github-provider"
STATIC_IP_NAME="${STATIC_IP_NAME:-planner-ip}"
ENV_FILE="${ENV_FILE:-deploy/env.production}"
GITHUB_REPO="offerbee-ai/Vacation-Planner"
SECRET_NAMES=(MAPS_CLIENT_API_KEY GOOGLE_OAUTH_CLIENT_ID GOOGLE_OAUTH_CLIENT_SECRET \
  JWT_SIGNING_SECRET SENDGRID_API_KEY OPENAI_API_KEY GEONAMES_API_KEY \
  AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY)

# scope every gcloud call below to the project without rewriting the
# operator's own default project
export CLOUDSDK_CORE_PROJECT="$PROJECT_ID"
RUNTIME_SA="${RUNTIME_SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"
DEPLOYER_SA="${DEPLOYER_SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"
PROJECT_NUMBER="$(gcloud projects describe "$PROJECT_ID" --format='value(projectNumber)')"

# IAM writes can race service-account creation (eventual consistency):
# retry briefly instead of failing the whole bootstrap.
retry_iam() {
  local attempt=0
  until gcloud "$@" >/dev/null 2>&1; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 6 ]; then
      echo "IAM binding failed after ${attempt} attempts: gcloud $*" >&2
      return 1
    fi
    sleep 10
  done
}

echo '--- 1. APIs'
gcloud services enable compute.googleapis.com artifactregistry.googleapis.com \
  secretmanager.googleapis.com iam.googleapis.com iamcredentials.googleapis.com \
  iap.googleapis.com sts.googleapis.com

echo '--- 2. Artifact Registry'
gcloud artifacts repositories describe "$AR_REPO" --location="$REGION" >/dev/null 2>&1 || \
  gcloud artifacts repositories create "$AR_REPO" --location="$REGION" --repository-format=docker

echo '--- 3. Secrets (created, then seeded on first run)'
for name in "${SECRET_NAMES[@]}"; do
  gcloud secrets describe "$name" >/dev/null 2>&1 || \
    gcloud secrets create "$name" --replication-policy=automatic
done

# The instance's own secrets: what its env file points variables at with
# SECRET_SOURCE_<NAME>=<secret> (deploy.sh reads the variable from that secret).
# Each holds a value made for this instance alone, such as a Maps key that
# allows only its IP, so they are created empty and filled in by hand.
INSTANCE_SECRETS="$(sed -n 's/^SECRET_SOURCE_[A-Z0-9_]*=//p' "$ENV_FILE")"
for name in $INSTANCE_SECRETS; do
  gcloud secrets describe "$name" >/dev/null 2>&1 || \
    gcloud secrets create "$name" --replication-policy=automatic
done

# secret_has_version NAME: true when the secret holds an enabled version. It
# asks for the version list, never the value. A lookup that fails (expired
# login, missing permission) stops the script: reading it as "no version"
# would add a freshly generated JWT signing secret on top of the live one.
secret_has_version() {
  local versions
  if ! versions="$(gcloud secrets versions list "$1" --filter='state=ENABLED' \
    --limit=1 --format='value(name)')"; then
    echo "could not list versions of secret $1; stopping before seeding anything" >&2
    exit 1
  fi
  [ -n "$versions" ]
}

# seed_secret NAME VALUE: adds a version only if the secret has none yet,
# so reruns never overwrite real values.
seed_secret() {
  if ! secret_has_version "$1"; then
    printf '%s' "$2" | gcloud secrets versions add "$1" --data-file=-
  fi
}

# fresh deployment: JWT signing secret is generated, never migrated
seed_secret JWT_SIGNING_SECRET "$(openssl rand -base64 48 | tr -d '\n')"

# MAPS_CLIENT_API_KEY is required for core search: taken from the
# environment, or prompted for when running interactively.
if ! secret_has_version MAPS_CLIENT_API_KEY; then
  if [ -n "${MAPS_CLIENT_API_KEY:-}" ]; then
    seed_secret MAPS_CLIENT_API_KEY "$MAPS_CLIENT_API_KEY"
  elif [ -t 0 ]; then
    read -r -p 'Enter MAPS_CLIENT_API_KEY: ' maps_key
    seed_secret MAPS_CLIENT_API_KEY "$maps_key"
  else
    echo 'WARNING: MAPS_CLIENT_API_KEY not seeded (export it and rerun, or add a version manually)' >&2
  fi
fi

# optional integrations: seeded with a placeholder so deploys succeed;
# replace when enabling the feature, then rerun deploy.sh:
#   printf '%s' 'REAL_VALUE' | gcloud secrets versions add NAME --data-file=-
for name in GOOGLE_OAUTH_CLIENT_ID GOOGLE_OAUTH_CLIENT_SECRET SENDGRID_API_KEY \
            OPENAI_API_KEY GEONAMES_API_KEY AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY; do
  seed_secret "$name" 'changeme'
done

echo '--- 4. Runtime service account'
gcloud iam service-accounts describe "$RUNTIME_SA" >/dev/null 2>&1 || \
  gcloud iam service-accounts create "$RUNTIME_SA_NAME" --display-name='planner VM runtime'
for role in roles/secretmanager.secretAccessor roles/artifactregistry.reader \
            roles/logging.logWriter roles/monitoring.metricWriter; do
  retry_iam projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${RUNTIME_SA}" --role="$role" --condition=None
done

echo '--- 5. Deployer SA + Workload Identity Federation'
gcloud iam service-accounts describe "$DEPLOYER_SA" >/dev/null 2>&1 || \
  gcloud iam service-accounts create "$DEPLOYER_SA_NAME" --display-name='GitHub Actions deployer'
gcloud iam workload-identity-pools describe "$WIF_POOL" --location=global >/dev/null 2>&1 || \
  gcloud iam workload-identity-pools create "$WIF_POOL" --location=global --display-name='GitHub'
gcloud iam workload-identity-pools providers describe "$WIF_PROVIDER" \
  --location=global --workload-identity-pool="$WIF_POOL" >/dev/null 2>&1 || \
  gcloud iam workload-identity-pools providers create-oidc "$WIF_PROVIDER" \
    --location=global --workload-identity-pool="$WIF_POOL" \
    --issuer-uri='https://token.actions.githubusercontent.com' \
    --attribute-mapping='google.subject=assertion.sub,attribute.repository=assertion.repository' \
    --attribute-condition="assertion.repository=='${GITHUB_REPO}'"
retry_iam iam service-accounts add-iam-policy-binding "$DEPLOYER_SA" \
  --role=roles/iam.workloadIdentityUser \
  --member="principalSet://iam.googleapis.com/projects/${PROJECT_NUMBER}/locations/global/workloadIdentityPools/${WIF_POOL}/attribute.repository/${GITHUB_REPO}"
for role in roles/artifactregistry.writer roles/compute.osAdminLogin \
            roles/iap.tunnelResourceAccessor roles/compute.viewer; do
  retry_iam projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${DEPLOYER_SA}" --role="$role" --condition=None
done
retry_iam iam service-accounts add-iam-policy-binding "$RUNTIME_SA" \
  --member="serviceAccount:${DEPLOYER_SA}" --role=roles/iam.serviceAccountUser

echo '--- 6. Network: static IP + firewall'
gcloud compute addresses describe "$STATIC_IP_NAME" --region="$REGION" >/dev/null 2>&1 || \
  gcloud compute addresses create "$STATIC_IP_NAME" --region="$REGION"
STATIC_IP="$(gcloud compute addresses describe "$STATIC_IP_NAME" --region="$REGION" --format='value(address)')"
gcloud compute firewall-rules describe allow-planner-web >/dev/null 2>&1 || \
  gcloud compute firewall-rules create allow-planner-web \
    --allow=tcp:80,tcp:443 --target-tags=planner-web --source-ranges=0.0.0.0/0
gcloud compute firewall-rules describe allow-iap-ssh >/dev/null 2>&1 || \
  gcloud compute firewall-rules create allow-iap-ssh \
    --allow=tcp:22 --source-ranges=35.235.240.0/20 --target-tags=planner-web

echo '--- 7. VM'
gcloud compute instances describe "$VM_NAME" --zone="$ZONE" >/dev/null 2>&1 || \
  gcloud compute instances create "$VM_NAME" \
    --zone="$ZONE" --machine-type=e2-small \
    --image-family=debian-12 --image-project=debian-cloud \
    --boot-disk-size=30GB --boot-disk-type=pd-balanced \
    --tags=planner-web \
    --address="$STATIC_IP" \
    --service-account="$RUNTIME_SA" --scopes=cloud-platform \
    --metadata=enable-oslogin=TRUE \
    --metadata-from-file=startup-script=deploy/startup-script.sh

echo '--- 8. Daily disk snapshots (7-day retention)'
gcloud compute resource-policies describe planner-daily-snap --region="$REGION" >/dev/null 2>&1 || \
  gcloud compute resource-policies create snapshot-schedule planner-daily-snap \
    --region="$REGION" --max-retention-days=7 --daily-schedule --start-time=09:00
gcloud compute disks describe "$VM_NAME" --zone="$ZONE" \
  --format='value(resourcePolicies)' | grep -q planner-daily-snap || \
  gcloud compute disks add-resource-policies "$VM_NAME" --zone="$ZONE" \
    --resource-policies=planner-daily-snap

SECRETS_WITHOUT_VALUE=""
for name in $INSTANCE_SECRETS; do
  secret_has_version "$name" || SECRETS_WITHOUT_VALUE="${SECRETS_WITHOUT_VALUE} ${name}"
done

WIF_PROVIDER_NAME="$(gcloud iam workload-identity-pools providers describe "$WIF_PROVIDER" \
  --location=global --workload-identity-pool="$WIF_POOL" --format='value(name)')"
cat <<SUMMARY

============================================================
Bootstrap complete.
  VM:             ${VM_NAME} (${ZONE})
  Static IP:      ${STATIC_IP}   <- point DNS A record for ${DOMAIN} here
  WIF provider:   ${WIF_PROVIDER_NAME}
  Deployer SA:    ${DEPLOYER_SA}
  Image path:     ${REGION}-docker.pkg.dev/${PROJECT_ID}/planner/backend
Next: add secret values (Task 5, step 3), then first deploy (Task 6).
============================================================
SUMMARY

if [ -n "$SECRETS_WITHOUT_VALUE" ]; then
  cat <<NEEDED
The first deploy of ${VM_NAME} fails until each of these has a value:
$(for name in $SECRETS_WITHOUT_VALUE; do echo "  ${name}"; done)
Add one with:
  printf '%s' 'VALUE' | gcloud secrets versions add NAME --project=${PROJECT_ID} --data-file=-
A Maps key belongs to this instance alone: restrict it to ${STATIC_IP} and to
the APIs the service calls (Places, Places (New), Geocoding).
NEEDED
fi
