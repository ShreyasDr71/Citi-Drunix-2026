#!/usr/bin/env bash
# Start (or update) Capital Jaal on a public server, with HTTPS.
#
#   deploy/up.sh
#
# Optional settings, from the environment or /etc/capitaljaal.env:
#   JAAL_SITE          public hostname. Default: <public-ip-with-dashes>.sslip.io,
#                      read from the EC2 metadata service, so the link follows
#                      the address when a stopped server comes back with a new one.
#   JAAL_IMAGE_PREFIX  pull prebuilt images from this registry path instead of
#                      building here (with JAAL_TAG, default latest).
#   JAAL_WRITES_PER_MINUTE  write limit per visitor address (default 60).
#
# Safe to run again: it changes only what differs. deploy/capitaljaal.service
# runs it at every boot.
set -euo pipefail
cd "$(dirname "$0")/.."

if [ -r /etc/capitaljaal.env ]; then
  set -a; . /etc/capitaljaal.env; set +a
fi

if [ -z "${JAAL_SITE:-}" ]; then
  md=http://169.254.169.254/latest
  token=$(curl -fsS -m 5 -X PUT "$md/api/token" -H 'X-aws-ec2-metadata-token-ttl-seconds: 60')
  ip=$(curl -fsS -m 5 -H "X-aws-ec2-metadata-token: $token" "$md/meta-data/public-ipv4")
  JAAL_SITE="${ip//./-}.sslip.io"
fi
export JAAL_SITE

files=(-f docker-compose.yml -f docker-compose.deploy.yml)
if [ -n "${JAAL_IMAGE_PREFIX:-}" ]; then
  files+=(-f docker-compose.images.yml)
  docker compose "${files[@]}" pull --quiet
  docker compose "${files[@]}" up -d --no-build --remove-orphans
else
  # Without this, every build gets a new image ID (the attestation carries a
  # timestamp), and Compose would recreate the app on each run.
  export BUILDX_NO_DEFAULT_ATTESTATIONS=1
  docker compose "${files[@]}" up -d --build --remove-orphans
fi

echo "waiting for the API"
for _ in $(seq 1 120); do
  if curl -fsS -m 5 http://127.0.0.1:${JAAL_PORT:-8480}/api/health 2>/dev/null | grep -q '"status":"ok"'; then
    echo "Capital Jaal is up: https://$JAAL_SITE"
    exit 0
  fi
  sleep 5
done
echo "the API did not become healthy in 10 minutes" >&2
docker compose "${files[@]}" ps -a >&2
exit 1
