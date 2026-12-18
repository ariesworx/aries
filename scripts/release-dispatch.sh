#!/bin/sh
# Tell a downstream repository that a release was published, through a
# GitHub App: .github/workflows/release-dispatch.yml runs it once the
# release workflow's hand-started run (sign-and-publish) has succeeded.
# RELEASING.md, "Dispatching a release downstream", has the App, the
# environment, the variables and the secret.
#
#   release-dispatch.sh check     decide, with no secret of the App's
#   release-dispatch.sh dispatch  send the dispatch
#
# check reads the run (RUN_EVENT, RUN_CONCLUSION, RUN_PATH, TAG) and the
# release (GET /repos/GITHUB_REPOSITORY/releases/tags/TAG and
# /releases/latest, with GH_TOKEN), and writes tag=TAG to GITHUB_OUTPUT
# only for a successful hand-started run of release.yml whose release is
# published, not a prerelease, tagged vMAJOR.MINOR.PATCH, signed
# (checksums.txt.sig) and the latest. Anything else is a notice, and so are
# RELEASE_DISPATCH_REPO and RELEASE_DISPATCH_APP_ID unset: a fork, or a
# copy nobody set up, dispatches nothing and succeeds.
#
# dispatch signs the App's JWT (RS256, iat a minute back, exp nine minutes
# on) with openssl and RELEASE_DISPATCH_APP_KEY, finds the App's
# installation on RELEASE_DISPATCH_REPO, takes a token for that one
# repository with contents: write alone, sends the repository_dispatch
# aries-release with client_payload.version TAG, and revokes the token
# on the way out, whatever happened. The JWT and the token are masked;
# they and the key reach curl and openssl in 0600 files and on stdin,
# never in an argv.
set -eu

usage() {
	echo 'usage: release-dispatch.sh check|dispatch' >&2
	exit 2
}

[ $# -eq 1 ] || usage
mode=$1
case $mode in check | dispatch) ;; *) usage ;; esac

fix_doc='RELEASING.md, "Dispatching a release downstream"'

# notice MESSAGE: dispatch nothing, and succeed.
notice() {
	printf '::notice::release-dispatch: %s; nothing dispatched\n' "$1"
	exit 0
}

# fail MESSAGE FIX: fail, saying what to do next.
fail() {
	printf '::error::release-dispatch: %s\n' "$1"
	printf 'fix: %s\n' "$2"
	exit 1
}

nl='
'

# matches VALUE ERE: VALUE, one line, is ERE whole. grep matches line by
# line, so a value with a newline is refused before it is asked.
matches() {
	case $1 in *"$nl"* | '') return 1 ;; esac
	printf '%s\n' "$1" | grep -Eqx "$2"
}

# is_release_tag TAG: vMAJOR.MINOR.PATCH, no prerelease, no leading zero.
is_release_tag() {
	matches "$1" 'v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)'
}

# lower TEXT: TEXT in lowercase, as GitHub compares owners and names.
lower() {
	printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

api=${GITHUB_API_URL:-https://api.github.com}
case $api in
https://*) ;;
*) fail "GITHUB_API_URL is not https" "run it on GitHub Actions, which sets GITHUB_API_URL" ;;
esac

umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/release-dispatch.XXXXXX")
token=
revoke() {
	[ -n "$token" ] || return 0
	headers "$token"
	status=$(curl -sS --proto =https --max-time 30 -X DELETE -H "@$tmp/headers" \
		-o "$tmp/response" -w '%{http_code}' "$api/installation/token") || status=000
	token=
	[ "$status" = 204 ]
}
cleanup() {
	rc=$?
	if ! revoke; then
		printf '::error::release-dispatch: the installation token was not revoked (HTTP %s); it expires within the hour\n' "$status"
		[ "$rc" -ne 0 ] || rc=1
	fi
	rm -rf -- "$tmp"
	exit "$rc"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# headers AUTH: the request headers, Authorization: Bearer AUTH among
# them, in a 0600 file that curl reads with -H @FILE.
headers() {
	{
		printf 'Accept: application/vnd.github+json\n'
		printf 'X-GitHub-Api-Version: 2022-11-28\n'
		printf 'Authorization: Bearer %s\n' "$1"
	} >"$tmp/headers"
}

# call METHOD PATH [BODY]: the API's answer in $tmp/response, its HTTP
# status in $status. BODY goes on stdin.
call() {
	if [ $# -ge 3 ]; then
		status=$(printf '%s' "$3" | curl -sS --proto =https --max-time 30 -X "$1" -H "@$tmp/headers" \
			--data-binary @- -o "$tmp/response" -w '%{http_code}' "$api$2") || status=000
	else
		status=$(curl -sS --proto =https --max-time 30 -X "$1" -H "@$tmp/headers" \
			-o "$tmp/response" -w '%{http_code}' "$api$2") || status=000
	fi
}

# api_error WHAT: the API's message, for an error line.
api_error() {
	msg=$(jq -r '.message // empty' "$tmp/response" 2>/dev/null || true)
	printf '%s failed: HTTP %s %s' "$1" "$status" "$msg"
}

# b64url: stdin as unpadded base64url.
b64url() {
	openssl base64 -A | tr '+/' '-_' | tr -d '='
}

check_settings() {
	repo=${RELEASE_DISPATCH_REPO:-}
	app_id=${RELEASE_DISPATCH_APP_ID:-}
	if [ -z "$repo" ] || [ -z "$app_id" ]; then
		notice "the repository variables RELEASE_DISPATCH_REPO and RELEASE_DISPATCH_APP_ID are not both set"
	fi
	matches "$repo" '[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+' ||
		fail "RELEASE_DISPATCH_REPO is not owner/name" "set the repository variable RELEASE_DISPATCH_REPO to the target's owner/name ($fix_doc)"
	matches "$app_id" '[0-9]+' ||
		fail "RELEASE_DISPATCH_APP_ID is not a number" "set the repository variable RELEASE_DISPATCH_APP_ID to the App's ID from its settings page ($fix_doc)"
}

do_check() {
	tag=${TAG:-}
	[ "${RUN_EVENT:-}" = workflow_dispatch ] ||
		notice "release's run was started by ${RUN_EVENT:-nothing}, not by hand (workflow_dispatch, which signs and publishes)"
	[ "${RUN_CONCLUSION:-}" = success ] ||
		notice "release's run concluded ${RUN_CONCLUSION:-nothing}, not success"
	[ "${RUN_PATH:-}" = .github/workflows/release.yml ] ||
		notice "the run is not .github/workflows/release.yml's"
	check_settings
	is_release_tag "$tag" || notice "the run's ref is not a vMAJOR.MINOR.PATCH tag"
	[ -n "${GITHUB_REPOSITORY:-}" ] || fail "GITHUB_REPOSITORY is not set" "run it on GitHub Actions"
	[ -n "${GH_TOKEN:-}" ] || fail "GH_TOKEN is not set" "give the step the workflow's token as GH_TOKEN"
	headers "$GH_TOKEN"
	unset GH_TOKEN
	call GET "/repos/$GITHUB_REPOSITORY/releases/tags/$tag"
	case $status in
	200) ;;
	404) notice "$tag has no published release" ;;
	*) fail "$(api_error "reading the release $tag")" "rerun the workflow once GitHub answers" ;;
	esac
	[ "$(jq -r '.tag_name' "$tmp/response")" = "$tag" ] || notice "the release read is not $tag's"
	[ "$(jq -r '.draft' "$tmp/response")" = false ] || notice "$tag is a draft"
	[ "$(jq -r '.prerelease' "$tmp/response")" = false ] || notice "$tag is a prerelease"
	[ "$(jq -r '[.assets[]?.name] | index("checksums.txt.sig") != null' "$tmp/response")" = true ] ||
		notice "$tag has no checksums.txt.sig"
	# A signing run re-run for an older release, after a newer one shipped,
	# would otherwise send the target back to it.
	call GET "/repos/$GITHUB_REPOSITORY/releases/latest"
	case $status in
	200) ;;
	404) notice "the repository has no latest release" ;;
	*) fail "$(api_error "reading the latest release")" "rerun the workflow once GitHub answers" ;;
	esac
	latest=$(jq -r '.tag_name' "$tmp/response")
	[ "$latest" = "$tag" ] || notice "$tag is not the latest release"
	[ -n "${GITHUB_OUTPUT:-}" ] || fail "GITHUB_OUTPUT is not set" "run it on GitHub Actions"
	printf 'tag=%s\n' "$tag" >>"$GITHUB_OUTPUT"
	printf 'release-dispatch: %s is published and signed; dispatching it to %s\n' "$tag" "$repo"
}

do_dispatch() {
	tag=${TAG:-}
	is_release_tag "$tag" || fail "TAG is not a vMAJOR.MINOR.PATCH tag" "dispatch runs only on the check job's tag"
	repo=${RELEASE_DISPATCH_REPO:-}
	app_id=${RELEASE_DISPATCH_APP_ID:-}
	[ -n "$repo" ] || fail "RELEASE_DISPATCH_REPO is not set" "set the repository variable RELEASE_DISPATCH_REPO ($fix_doc)"
	[ -n "$app_id" ] || fail "RELEASE_DISPATCH_APP_ID is not set" "set the repository variable RELEASE_DISPATCH_APP_ID ($fix_doc)"
	check_settings

	key=${RELEASE_DISPATCH_APP_KEY:-}
	unset RELEASE_DISPATCH_APP_KEY
	case $key in
	*'-----BEGIN '*'PRIVATE KEY-----'*) ;;
	'') fail "the secret RELEASE_DISPATCH_APP_KEY is not set" "add the App's private key (.pem) as the secret RELEASE_DISPATCH_APP_KEY of the environment release-dispatch ($fix_doc)" ;;
	*) fail "the secret RELEASE_DISPATCH_APP_KEY is not a PEM private key" "replace it with the whole .pem the App's settings page generated, BEGIN and END lines included ($fix_doc)" ;;
	esac
	printf '%s\n' "$key" >"$tmp/key.pem"
	key=

	now=$(date +%s)
	jwt_header=$(printf '%s' '{"alg":"RS256","typ":"JWT"}' | b64url)
	jwt_claims=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' "$((now - 60))" "$((now + 540))" "$app_id" | b64url)
	printf '%s' "$jwt_header.$jwt_claims" | openssl dgst -sha256 -sign "$tmp/key.pem" -binary >"$tmp/sig" ||
		fail "openssl could not sign with RELEASE_DISPATCH_APP_KEY" "replace the secret with the App's private key, generated on its settings page ($fix_doc)"
	rm -f -- "$tmp/key.pem"
	jwt="$jwt_header.$jwt_claims.$(b64url <"$tmp/sig")"
	echo "::add-mask::$jwt"
	headers "$jwt"

	call GET "/repos/$repo/installation"
	case $status in
	200) ;;
	404) fail "the App $app_id is not installed on $repo" "install the App on $repo, and on it alone ($fix_doc)" ;;
	*) fail "$(api_error "finding the App's installation on $repo")" "check RELEASE_DISPATCH_APP_ID and the key, then rerun ($fix_doc)" ;;
	esac
	installation=$(jq -r '.id' "$tmp/response")
	matches "$installation" '[0-9]+' || fail "the installation's id is not a number" "rerun; if it persists, reinstall the App on $repo"

	body=$(jq -cn --arg name "${repo#*/}" '{repositories: [$name], permissions: {contents: "write"}}')
	call POST "/app/installations/$installation/access_tokens" "$body"
	[ "$status" = 201 ] ||
		fail "$(api_error "taking an installation token")" "give the App Contents: read and write, accept its new permissions on $repo, then rerun ($fix_doc)"
	token=$(jq -r '.token // empty' "$tmp/response")
	[ -n "$token" ] || fail "the API gave no token" "rerun the workflow"
	echo "::add-mask::$token"
	jwt=
	# GitHub adds metadata: read to every token; anything else is wider
	# than asked for.
	extra=$(jq -r '.permissions // {} | to_entries | map(select(.key != "metadata" and (.key != "contents" or .value != "write"))) | map(.key + ":" + .value) | join(",")' "$tmp/response")
	[ -z "$extra" ] || fail "the token has permissions beyond contents: write ($extra)" "give the App Contents: read and write alone ($fix_doc)"
	[ "$(jq -r '.permissions.contents // empty' "$tmp/response")" = write ] ||
		fail "the token lacks contents: write" "give the App Contents: read and write, and accept it on $repo ($fix_doc)"
	[ "$(lower "$(jq -r '[.repositories[]?.full_name] | join(",")' "$tmp/response")")" = "$(lower "$repo")" ] ||
		fail "the token is not for $repo alone" "install the App on $repo alone ($fix_doc)"

	headers "$token"
	body=$(jq -cn --arg v "$tag" '{event_type: "aries-release", client_payload: {version: $v}}')
	call POST "/repos/$repo/dispatches" "$body"
	[ "$status" = 204 ] ||
		fail "$(api_error "dispatching aries-release to $repo")" "check the App has Contents: read and write on $repo, then rerun ($fix_doc)"
	printf 'release-dispatch: sent aries-release %s to %s\n' "$tag" "$repo"
}

case $mode in
check) do_check ;;
dispatch) do_dispatch ;;
esac
