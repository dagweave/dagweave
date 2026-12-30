# Releasing

This repository is the source of truth for dagweave. App work, charts, images and releases all happen here. The old private repo (dagweave-private) is frozen and no hosted deployment exists, so nothing deploys from a release.

A release is a `v*` tag on `main`, for example `v0.1.6`. Pushing the tag runs `.github/workflows/release.yml`, which:

- builds the api and web images and pushes them to `ghcr.io/dagweave/oss/api` and `ghcr.io/dagweave/oss/web`, tagged with the version,
- signs each image with cosign, keyless,
- packages `charts/dagweave` with `scripts/release-chart.sh`, which lints and renders it and fails unless the tag is `vX.Y.Z` and the chart's version, appVersion and image tags all equal it, then pushes it to `oci://ghcr.io/dagweave/oss/dagweave`,
- creates the tag's GitHub Release page with generated notes, and leaves a page that already exists as it is.

The images and the chart share the tag. The chart's version, its appVersion and the image tag all equal the git tag with its `v`, so `v0.1.5` is chart `v0.1.5`, appVersion `v0.1.5` and images `:v0.1.5`. Charts up to 0.1.4 were published without the `v`; pass the `v` form from v0.1.5 on, for example `helm install --version v0.1.5`. One tag releases all three. Cut the tag from a `main` commit whose checks are green. A merge to `main` does not release by itself.

To release, tag the commit and push the tag:

```sh
git tag v0.1.6 <commit-on-main>
git push origin v0.1.6
```

An earlier design, in which a green push to `main` released itself through a timer that deployed to hosted boxes, is gone with the hosted stack. If the private repo's ADR 0349 (a green push releases itself) comes up, it is superseded by this page.
