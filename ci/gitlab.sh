#!/bin/sh
# This script connects the CI jobs to the GitLab project of retrospectrum
# through the GitLab API. The jobs in GitLab and in the GitHub mirror run it
# with one of these commands.
#
#   sh ci/gitlab.sh status STATE NAME   sets the state of the GitHub job NAME in the GitLab pipeline
#   sh ci/gitlab.sh upload FILE...      adds files to the package retrospectrum of VERSION
#   sh ci/gitlab.sh release             writes SHA256SUMS and creates the GitLab release of the tag
#   sh ci/gitlab.sh publish             starts the job release of the tag when all archives are uploaded
#
# The script authenticates with the job token and uses the project of the
# pipeline when it runs in GitLab CI. It authenticates with the access
# token in GITLAB_TOKEN and uses the project rengarenk/retrospectrum when it
# runs in GitHub Actions. See docs/CI.md for the token.
set -eu

api=${CI_API_V4_URL:-https://gitlab.com/api/v4}
project=${CI_PROJECT_ID:-rengarenk%2Fretrospectrum}
package=retrospectrum
# The release command requires an archive for each of these platforms.
platforms="darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 freebsd/amd64 freebsd/arm64 openbsd/amd64 openbsd/arm64 netbsd/amd64 netbsd/arm64"

response=$(mktemp)
trap 'rm -f "$response"' EXIT

usage() {
  echo "usage: sh ci/gitlab.sh status STATE NAME | upload FILE... | release | publish"
  exit 2
}

# authorization prints the header that authenticates the requests of this
# job. The script passes the header to curl on its standard input, because
# other processes could read it in the arguments of curl.
authorization() {
  if [ -n "${CI_JOB_TOKEN:-}" ]; then
    printf 'JOB-TOKEN: %s\n' "$CI_JOB_TOKEN"
  elif [ -n "${GITLAB_TOKEN:-}" ]; then
    printf 'PRIVATE-TOKEN: %s\n' "$GITLAB_TOKEN"
  fi
}

require_token() {
  if [ -z "${CI_JOB_TOKEN:-}${GITLAB_TOKEN:-}" ]; then
    echo "GITLAB_TOKEN is not set. It is a secret of the mirror in GitHub (see docs/CI.md)."
    exit 1
  fi
}

# request METHOD URL OUTPUT [CURL_OPTION...] sends a request with the
# token and writes the body of the response to OUTPUT. It prints the HTTP
# status, followed by the target of a redirection. It does not follow
# redirections, because curl would send the token to their target as well.
# The function sends the request again, up to five times in all, when
# GitLab answers 409 (another update of the same commit is in progress),
# 429 or a server error, or when the connection fails.
request() {
  method=$1
  url=$2
  output=$3
  shift 3
  attempt=1
  while :; do
    reply=$(authorization | curl --silent --show-error --connect-timeout 30 --request "$method" \
      --header @- --output "$output" --write-out '%{http_code} %{redirect_url}' "$@" "$url") || reply="000 "
    case $reply in
    409\ * | 429\ * | 5??\ * | 000\ *) ;;
    *) break ;;
    esac
    if [ "$attempt" -ge 5 ]; then
      break
    fi
    sleep $((attempt * 5))
    attempt=$((attempt + 1))
  done
  echo "$reply"
}

# report_status STATE NAME sets the state of the GitHub job NAME in the
# GitLab pipeline of the commit and its branch or tag. STATE is running, or
# the status of the finished job in GitHub. That status is success, failure
# or cancelled. GitLab lists the job in the stage external of the pipeline,
# with a link to the run in GitHub. The result of the job does not depend
# on GitLab. Therefore, a report that fails prints a warning instead of
# failing the job.
report_status() {
  if [ $# -ne 2 ]; then
    usage
  fi
  case $1 in
  running | success) state=$1 ;;
  failure) state=failed ;;
  cancelled) state=canceled ;;
  *)
    echo "the state $1 is unknown (use running, success, failure or cancelled)"
    exit 2
    ;;
  esac
  name=$2
  : "${GITHUB_SHA:?the status command runs in GitHub Actions}"
  if [ -z "${GITLAB_TOKEN:-}" ]; then
    echo "::warning::The secret GITLAB_TOKEN is not set. Therefore, GitLab does not list the job $name (see docs/CI.md)."
    return
  fi
  reply=$(request POST "$api/projects/$project/statuses/$GITHUB_SHA" "$response" \
    --data-urlencode "state=$state" \
    --data-urlencode "name=$name" \
    --data-urlencode "ref=$GITHUB_REF_NAME" \
    --data-urlencode "target_url=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID/attempts/$GITHUB_RUN_ATTEMPT" \
    --data-urlencode "description=GitHub Actions, workflow $GITHUB_WORKFLOW")
  case $reply in
  2??\ *) echo "GitLab lists the job $name as $state." ;;
  *) echo "::warning::GitLab did not accept the state $state of the job $name (HTTP ${reply%% *}): $(cat "$response")" ;;
  esac
}

# upload_files FILE... adds the files to the package retrospectrum of
# VERSION in the package registry of the project. A job uploads its file
# again when it runs again. GitLab then keeps both files. A download
# returns the newer one.
upload_files() {
  if [ $# -eq 0 ]; then
    usage
  fi
  : "${VERSION:?VERSION is not set}"
  require_token
  for file in "$@"; do
    if [ ! -f "$file" ]; then
      echo "the file $file does not exist"
      exit 1
    fi
    name=$(basename "$file")
    reply=$(request PUT "$api/projects/$project/packages/generic/$package/$VERSION/$name" "$response" \
      --upload-file "$file")
    case $reply in
    2??\ *) echo "uploaded $name to the package $package $VERSION" ;;
    *)
      echo "GitLab did not accept $name (HTTP ${reply%% *}): $(cat "$response")"
      exit 1
      ;;
    esac
  done
}

# download VERSION FILE DIRECTORY downloads FILE from the package of
# VERSION into DIRECTORY. It returns 1 when the package does not contain
# FILE. GitLab.com redirects downloads to its object storage. The function
# follows such a redirection without the token, because the address of the
# target contains its own signature.
download() {
  reply=$(request GET "$api/projects/$project/packages/generic/$package/$1/$2" "$3/$2")
  case $reply in
  200\ *) ;;
  30?\ *) curl --silent --show-error --fail --location --retry 3 --output "$3/$2" "${reply#* }" ;;
  404\ *)
    rm -f "$3/$2"
    return 1
    ;;
  *)
    echo "GitLab did not return $2 (HTTP ${reply%% *}): $(cat "$3/$2")"
    exit 1
    ;;
  esac
}

# release_notes TAG prints the notes of the release. The notes start with
# the message of TAG if it is an annotated tag. Then they list the subjects
# of the commits since the previous tag.
release_notes() {
  if [ -n "${CI_COMMIT_TAG_MESSAGE:-}" ]; then
    printf '%s\n\n' "$CI_COMMIT_TAG_MESSAGE"
  fi
  git fetch --quiet --tags origin
  previous=$(git describe --tags --abbrev=0 --match 'v[0-9]*' "$1^" 2>/dev/null || true)
  if [ -n "$previous" ]; then
    printf '## Changes since %s\n\n' "$previous"
    git log --no-merges --format='* %s' "$previous..$1"
  else
    printf '## Changes\n\n'
    git log --no-merges --format='* %s' "$1"
  fi
}

# asset_link VERSION FILE prints the link of the release to FILE in the
# package of VERSION, as JSON. The direct path also gives the file a
# permanent address under the release, such as
# https://gitlab.com/rengarenk/retrospectrum/-/releases/v0.9.0/downloads/SHA256SUMS.
asset_link() {
  jq --null-input --arg name "$2" --arg url "$api/projects/$project/packages/generic/$package/$1/$2" \
    '{name: $name, url: $url, direct_asset_path: ("/" + $name),
      link_type: (if $name == "SHA256SUMS" then "other" else "package" end)}'
}

# create_release checks that the package of the tag contains the archives
# of all platforms. Then it writes SHA256SUMS, adds the file to the package
# and creates the GitLab release with links to the files of the package.
create_release() {
  tag=${CI_COMMIT_TAG:?the release command runs in a GitLab pipeline for a tag}
  version=${tag#v}
  directory=dist/release
  rm -rf "$directory"
  mkdir -p "$directory"

  files=""
  missing=""
  for platform in $platforms; do
    file=$package-$version-${platform%/*}-${platform#*/}.tar.gz
    files="$files $file"
    if download "$version" "$file" "$directory"; then
      echo "downloaded $file"
    else
      missing="$missing $file"
    fi
  done
  if [ -n "$missing" ]; then
    echo "The package $package $version does not contain these archives yet:"
    for file in $missing; do
      echo "  $file"
    done
    echo "Run this job again after the jobs in the stage external have finished."
    exit 1
  fi

  (cd "$directory" && sha256sum ./*.tar.gz | sed 's| \./| |' > SHA256SUMS)
  cat "$directory/SHA256SUMS"
  VERSION=$version
  upload_files "$directory/SHA256SUMS"

  release_notes "$tag" > "$directory/notes.md"
  links=$(for file in $files SHA256SUMS; do asset_link "$version" "$file"; done | jq --slurp --compact-output .)
  glab release create "$tag" --repo "$CI_PROJECT_URL" --name "retrospectrum $version" \
    --notes-file "$directory/notes.md" --assets-links "$links" --no-update
}

# missing_archives VERSION prints the names of the archives that the
# package of VERSION does not contain yet, one on each line. It reads the
# list of files of the package instead of downloading the archives.
missing_archives() {
  reply=$(request GET "$api/projects/$project/packages?package_type=generic&package_name=$package&package_version=$1" "$response")
  case $reply in
  200\ *) ;;
  *)
    echo "GitLab did not list the package $package $1 (HTTP ${reply%% *}): $(cat "$response")" >&2
    exit 1
    ;;
  esac
  package_id=$(jq --arg version "$1" 'map(select(.version == $version)) | .[0].id // empty' "$response")
  uploaded=""
  if [ -n "$package_id" ]; then
    reply=$(request GET "$api/projects/$project/packages/$package_id/package_files?per_page=100" "$response")
    case $reply in
    200\ *) uploaded=$(jq -r '.[].file_name' "$response") ;;
    *)
      echo "GitLab did not list the files of the package $package $1 (HTTP ${reply%% *}): $(cat "$response")" >&2
      exit 1
      ;;
    esac
  fi
  for platform in $platforms; do
    file=$package-$1-${platform%/*}-${platform#*/}.tar.gz
    if ! printf '%s\n' "$uploaded" | grep -qxF "$file"; then
      echo "$file"
    fi
  done
}

# start_release starts the manual job release in the GitLab pipeline of the
# tag, when the package contains the archives of all platforms. The last job
# of the release workflow in GitHub runs it for alpha tags, such as
# v0.1.0-alpha.1. Thus, these tags are released without a manual step. The
# token's account must be allowed to run jobs for the tag. A missing archive
# or a job that is not ready prints a warning and leaves the release to you.
start_release() {
  : "${GITHUB_SHA:?the publish command runs in GitHub Actions}"
  : "${VERSION:?VERSION is not set}"
  require_token
  tag=$GITHUB_REF_NAME
  missing=$(missing_archives "$VERSION")
  if [ -n "$missing" ]; then
    missing=$(printf '%s' "$missing" | tr '\n' ' ')
    echo "::warning::The package $package $VERSION does not contain these archives yet: $missing. Run the job release of the tag $tag in GitLab after they are uploaded."
    return
  fi

  reply=$(request GET "$api/projects/$project/pipelines?ref=$tag&sha=$GITHUB_SHA&order_by=id&sort=desc&per_page=1" "$response")
  pipeline=$(jq '.[0].id // empty' "$response" 2>/dev/null || true)
  if [ -z "$pipeline" ]; then
    echo "GitLab did not return the pipeline of the tag $tag (HTTP ${reply%% *}): $(cat "$response")"
    exit 1
  fi
  reply=$(request GET "$api/projects/$project/pipelines/$pipeline/jobs?per_page=100" "$response")
  job=$(jq -c 'map(select(.name == "release")) | sort_by(.id) | last // empty | {id, status}' "$response" 2>/dev/null || true)
  if [ -z "$job" ]; then
    echo "The pipeline $pipeline of the tag $tag does not contain the job release (HTTP ${reply%% *})."
    exit 1
  fi
  job_id=$(printf '%s' "$job" | jq '.id')
  status=$(printf '%s' "$job" | jq -r '.status')
  case $status in
  manual) ;;
  success)
    echo "The job release of the tag $tag has already run."
    return
    ;;
  *)
    echo "::warning::The job release of the tag $tag is $status. Therefore, it cannot be started. Run it in GitLab after the jobs before it have finished."
    return
    ;;
  esac
  reply=$(request POST "$api/projects/$project/jobs/$job_id/play" "$response")
  case $reply in
  2??\ *) echo "started the job release of the tag $tag: $(jq -r '.web_url' "$response")" ;;
  *)
    echo "GitLab did not start the job release of the tag $tag (HTTP ${reply%% *}): $(cat "$response")"
    exit 1
    ;;
  esac
}

command=${1:-}
if [ $# -gt 0 ]; then
  shift
fi
case $command in
status) report_status "$@" ;;
upload) upload_files "$@" ;;
release) create_release ;;
publish) start_release ;;
*) usage ;;
esac
