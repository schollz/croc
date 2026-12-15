#!/usr/bin/env bash
# Sign the croc startup banner and update its existing Cloudflare TXT record.
# Use the root .env, exported Cloudflare credentials, or "cf auth login".
set -euo pipefail

usage() {
  echo "Usage: $0 [--dry-run] [message-file]"
  echo "Defaults to message.txt in the repository root. Use - for stdin."
  echo "An empty or whitespace-only message hides the banner until the next nonempty update."
}

dry_run=false
case "${1:-}" in
  --dry-run) dry_run=true; shift ;;
  -h|--help) usage; exit 0 ;;
esac
if (( $# > 1 )) || [[ ${1:-} == -?* ]]; then
  usage >&2
  exit 2
fi

name=message.getcroc.com
root=$(cd "$(dirname "$0")/.." && pwd)
file=${1:-"$root/message.txt"}

sign_message() {
  cd "$root"
  go run ./scripts/sign-message
}

if [[ $file == - ]]; then
  signed=$(sign_message)
else
  signed=$(sign_message < "$file")
fi
body=$(jq -nce --arg content "$signed" 'if $content != "" then {content: $content} else error("Empty TXT value") end')

# Read only the two Cloudflare settings, without executing shell code from .env.
# A zone ID avoids requiring Zone Read to resolve the domain name.
if [[ -f $root/.env && -z ${CLOUDFLARE_API_TOKEN:-} ]]; then
  while IFS= read -r line || [[ -n $line ]]; do
    line=${line%$'\r'}
    case "$line" in
      CLOUDFLARE_API_TOKEN=*) export CLOUDFLARE_API_TOKEN="${line#*=}" ;;
      CLOUDFLARE_ZONE_ID=*) CLOUDFLARE_ZONE_ID="${line#*=}" ;;
    esac
  done < "$root/.env"
fi
zone=${CLOUDFLARE_ZONE_ID:-getcroc.com}

# Fail closed if the record was deleted or a second TXT record was added.
record=$(cf dns records list --zone "$zone" --name "$name" --type TXT --quiet |
  jq -ce --arg name "$name" '
    if length == 1 and .[0].name == $name and .[0].type == "TXT"
       and (.[0].id | test("^[0-9a-f]{32}$"))
    then .[0] else error("Expected exactly one TXT record at " + $name) end')
id=$(jq -er '.id' <<< "$record")
edit=(cf dns records edit "$id" --zone "$zone" --body "$body")

if [[ $dry_run == true ]]; then
  "${edit[@]}" --dry-run
  exit 0
fi

matches_message() {
  # Cloudflare splits long values into adjacent quoted strings. Decode each
  # string before joining so escaped quotes and message spacing survive.
  jq -e --arg id "$id" --arg name "$name" --arg signed "$signed" '
    .id == $id and .name == $name and .type == "TXT" and
    ([.content | scan("\"(?:[^\"\\\\]|\\\\.)*\"") | fromjson] | join("")) == ($signed | fromjson)
  ' >/dev/null
}

if matches_message <<< "$record"; then
  echo "$name already contains this signed message."
  exit 0
fi

updated=$("${edit[@]}")
if ! matches_message <<< "$updated"; then
  echo "Cloudflare returned an unexpected record. Check $name before retrying." >&2
  exit 1
fi
echo "Published and verified the signed TXT record at $name."
