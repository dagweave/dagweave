# Instructions for AI agents

This repo, github.com/dagweave/dagweave, is the source of truth for dagweave. Do all app work here. dagweave-private is frozen and takes no new work.

## Releases

A release is a `v*` tag pushed to this repo. The tag runs `.github/workflows/release.yml`, which publishes the api and web images and the Helm chart under `ghcr.io/dagweave/oss`. The images and the chart share the tag: the chart version, appVersion and image tag all equal the git tag with its `v` (`v0.1.5`; charts up to 0.1.4 have no `v`), packaged by `scripts/release-chart.sh`. A merge to `main` does not release. See `docs/releasing.md`.
