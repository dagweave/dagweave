#!/usr/bin/env bash
# The Argo tag the app hands a first-run user, against the tag the connector's
# enrol test installs. go.mod is a different fact: it pins the client library, so
# comparing against it would flag a bump that leaves both packages we import
# byte-identical. What the modal has to agree with is a release somebody stood a
# cluster up on, which is what the enrol test does with that exact tag before
# proving a connector enrols against it. Equal numbers carry that evidence.
# Reads the enrol test at CONNECTOR_REF, as proto-drift reads the protos.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root" || exit 2

modal=web/src/ConnectorsModal.tsx
[ -f "$modal" ] || {
	echo "recipe-drift: $modal is missing, and it is what holds the recipe." >&2
	exit 2
}

# The tag out of the release URL the recipe applies.
recipe="$(sed -nE 's#.*argo-workflows/releases/download/(v[0-9][^/]*)/.*#\1#p' "$modal" | head -1)"
[ -n "$recipe" ] || {
	echo "recipe-drift: no Argo release URL in $modal, so the recipe is pinned to nothing this can read." >&2
	echo "       If the recipe stopped installing Argo, delete this gate rather than leaving it green." >&2
	exit 2
}

dir="${1:-}"
ref="${2:-}"
[ -n "$dir" ] || dir="$(cd "$(dirname "$(git rev-parse --git-common-dir)")" && pwd -P)/../connector"

if [ ! -d "$dir" ]; then
	# One side lives in another repo, so with no checkout there is nothing to
	# compare. Say the number that went unchecked instead of reporting a pass.
	cat >&2 <<-EOF
		recipe-drift: no connector checkout at $dir, so nothing was compared.
		       The app hands new users Argo $recipe and this run did not ask whether the
		       connector's enrol test still installs it. Pass the checkout as \$1 to find out.
	EOF
	exit 0
fi

enrol=hack/enrol-cluster-test.sh
if [ "${RECIPE_DRIFT_ALLOW_DIRTY:-}" = "1" ]; then
	# Only on request, for someone moving the tag in a connector tree they have not committed yet.
	what="the working tree at $dir"
	body="$(cat "$dir/$enrol" 2>/dev/null)"
else
	[ -n "$ref" ] || {
		echo "recipe-drift: no connector commit to read $enrol at. make recipe-drift passes CONNECTOR_REF as \$2." >&2
		exit 2
	}
	what="connector $ref"
	# Fetches when this clone has not seen the commit, as proto-drift does.
	git -C "$dir" cat-file -e "$ref^{commit}" 2>/dev/null || git -C "$dir" fetch --quiet origin
	git -C "$dir" cat-file -e "$ref^{commit}" 2>/dev/null || {
		echo "recipe-drift: connector commit $ref is not in the history of $dir, even after fetching its origin." >&2
		echo "       A tree with no git history can only be read as it stands, with RECIPE_DRIFT_ALLOW_DIRTY=1." >&2
		exit 2
	}
	body="$(git -C "$dir" show "$ref:$enrol" 2>/dev/null)"
fi
[ -n "$body" ] || {
	echo "recipe-drift: no $enrol in $what, and it is what stands a cluster up on the tag the recipe names." >&2
	exit 2
}

tested="$(printf '%s\n' "$body" | sed -nE 's#.*ENROL_TEST_ARGO_VERSION:-(v[0-9][^}]*)\}.*#\1#p' | head -1)"
[ -n "$tested" ] || {
	echo "recipe-drift: $enrol in $what no longer names an Argo tag, so the recipe is compared against nothing." >&2
	exit 2
}

if [ "$recipe" != "$tested" ]; then
	cat >&2 <<-EOF
		recipe-drift: the app tells a first-run user to install Argo $recipe, and the
		       connector is only proved to enrol against $tested, read from $enrol in $what.

		       $modal holds the release URL; $enrol holds the tag it installs. Whichever
		       moved, the other has to follow, or the first cluster a new user builds runs
		       an Argo no connector was ever enrolled against. When the connector moved it,
		       CONNECTOR_REF in the Makefile moves in the same commit as the recipe.
	EOF
	exit 1
fi

echo "recipe-drift: the app's local-cluster recipe installs Argo $tested, which is what the connector's enrol test proves enrolment against, read in $what."
