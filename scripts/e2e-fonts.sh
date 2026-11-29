#!/usr/bin/env bash
# Prints a fontconfig file that offers DejaVu and nothing else, for the e2e run.
#
# `monospace` resolves to DejaVu Sans Mono for a developer and to DejaVu Sans for
# the CI runner user, whose profile carries no mono face. The cluster picker's
# labels are var(--font-mono), so the two users laid out different text and a fit
# measured locally could overflow in CI. Chromium comes from nixpkgs, and pinning
# the fonts too gives every user the same layout.
set -euo pipefail

# shellcheck disable=SC2016 # the ${...} below is Nix's, and the shell must not touch it
exec nix build --no-link --print-out-paths --impure --expr \
  'let p = (builtins.getFlake "nixpkgs").legacyPackages.${builtins.currentSystem};
   in p.makeFontsConf { fontDirectories = [ p.dejavu_fonts ]; }'
