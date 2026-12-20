#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
remote_host="${DEPLOY_HOST:-ugreen-nas}"
deploy_dir="${ASKABLE_DEPLOY_DIR:-/volume1/docker/shiguang-deploy/askable-service}"
image_tag="${ASKABLE_IMAGE_TAG:-latest}"

echo "[askable-service] deploying tag=$image_tag to $remote_host:$deploy_dir"
ssh "$remote_host" "mkdir -p '$deploy_dir/data'"
scp -O "$script_dir/docker-compose.nas.yml" "$remote_host:$deploy_dir/docker-compose.nas.yml"
scp -O "$script_dir/askable.env.example" "$remote_host:$deploy_dir/askable.env.example"

ssh "$remote_host" "set -eu
  cd '$deploy_dir'
  if [ ! -f askable.env ]; then
    cp askable.env.example askable.env
  fi
  sed -i '/^ASKABLE_IMAGE_TAG=/d' askable.env
  echo 'ASKABLE_IMAGE_TAG=$image_tag' >> askable.env
  docker compose --env-file askable.env -f docker-compose.nas.yml pull askable-service
  docker compose --env-file askable.env -f docker-compose.nas.yml up -d --remove-orphans askable-service
  docker compose --env-file askable.env -f docker-compose.nas.yml ps
"
