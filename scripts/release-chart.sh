#!/bin/sh
# The release chart. The chart version, its appVersion and the api and web image tag are all the git tag, so
# `helm install --version v0.1.4` runs the images tagged v0.1.4.
#   release-chart.sh release TAG OCI_REPO   package, check, push (OCI_REPO empty: stop after the check)
#   release-chart.sh ci                     package the working tree as v0.0.0-ci and check it
#   release-chart.sh check TGZ TAG          fail unless TGZ lints, renders, and its version, appVersion and images are TAG
set -eu
cd "$(dirname "$0")/.."

# What the chart needs to render, none of it reaching the output but the image tags.
render() {
  helm template x "$1" --set installConnector=false --set appUrl=https://app.example.com \
    --set artifactUrl=https://artifacts.example.com --set server.admin.email=a@example.com \
    --set server.database.existingSecret=db
}

check() {
  tgz=$1 tag=$2
  if ! helm lint "$tgz" --set installConnector=false --set appUrl=https://app.example.com \
    --set artifactUrl=https://artifacts.example.com --set server.admin.email=a@example.com \
    --set server.database.existingSecret=db >&2; then
    echo "release-chart: helm lint fails on $tgz" >&2
    exit 1
  fi
  meta=$(helm show chart "$tgz")
  version=$(printf '%s\n' "$meta" | sed -n 's/^version: *//p')
  app=$(printf '%s\n' "$meta" | sed -n 's/^appVersion: *//p' | tr -d '"')
  if [ "$version" != "$tag" ] || [ "$app" != "$tag" ]; then
    echo "release-chart: want version and appVersion $tag, got version $version appVersion $app" >&2
    exit 1
  fi
  rendered=$(render "$tgz") || { echo "release-chart: helm template fails on $tgz" >&2; exit 1; }
  images=$(printf '%s\n' "$rendered" | sed -n 's/^ *image: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' | grep '/oss/\(api\|web\):' || true)
  if [ "$(printf '%s\n' "$images" | grep -c .)" -lt 2 ] || printf '%s\n' "$images" | grep -qv ":$tag\$"; then
    echo "release-chart: the api and web images do not both render as $tag:" >&2
    printf '%s\n' "$images" >&2
    exit 1
  fi
}

case ${1:-} in
check) check "$2" "$3" ;;
ci)
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  helm package charts/dagweave --version v0.0.0-ci --app-version v0.0.0-ci --destination "$tmp" >/dev/null
  check "$tmp/dagweave-v0.0.0-ci.tgz" v0.0.0-ci
  ;;
release)
  tag=$2 repo=${3:-}
  case $tag in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *)
    echo "release-chart: $tag is not a vMAJOR.MINOR.PATCH tag" >&2
    exit 1
    ;;
  esac
  dist=${DIST:-dist}
  helm dependency build charts/dagweave
  helm package charts/dagweave --version "$tag" --app-version "$tag" --destination "$dist"
  check "$dist/dagweave-$tag.tgz" "$tag"
  [ -n "$repo" ] || exit 0
  # GHCR sometimes answers "not found" for the manifest it has just stored, which fails helm's
  # tag step after the push. The push is idempotent, so retry it.
  for attempt in 1 2 3 4 5; do
    helm push "$dist/dagweave-$tag.tgz" "$repo" && exit 0
    sleep $((attempt * 5))
  done
  exit 1
  ;;
*)
  echo "usage: release-chart.sh release TAG OCI_REPO | ci | check TGZ TAG" >&2
  exit 2
  ;;
esac
