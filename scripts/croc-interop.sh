#!/usr/bin/env bash
# Transfer files between akesi and an upstream croc release in both
# directions, through an akesi relay and through a croc relay.
#
# Usage: scripts/croc-interop.sh AKESI_BINARY CROC_BINARY
set -euo pipefail

akesi=$(realpath "$1")
croc=$(realpath "$2")
work=$(mktemp -d)
relay_pid=
cleanup() {
  if [ -n "$relay_pid" ]; then
    kill "$relay_pid" 2>/dev/null || true
    wait "$relay_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
export HOME="$work/home"
unset XDG_CONFIG_HOME AKESI_CONFIG_DIR CROC_CONFIG_DIR AKESI_SECRET CROC_SECRET
mkdir -p "$HOME"

pass=interop-pass
base_port=19109
ports="$base_port,$((base_port + 1)),$((base_port + 2)),$((base_port + 3)),$((base_port + 4))"
relay="127.0.0.1:$base_port"

start_relay() {
  local binary=$1
  "$binary" --pass "$pass" relay --host 127.0.0.1 --ports "$ports" >"$work/relay.log" 2>&1 &
  relay_pid=$!
  for _ in $(seq 50); do
    if (exec 3<>"/dev/tcp/127.0.0.1/$base_port") 2>/dev/null; then
      return 0
    fi
    sleep 0.2
  done
  cat "$work/relay.log" >&2
  echo "relay $binary did not start" >&2
  return 1
}

stop_relay() {
  kill "$relay_pid" 2>/dev/null || true
  wait "$relay_pid" 2>/dev/null || true
  relay_pid=
}

# transfer NAME SENDER RECEIVER SECRET_VARIABLE CODE
transfer() {
  local name=$1 sender=$2 receiver=$3 secret_variable=$4 code=$5
  local dir="$work/$name"
  mkdir -p "$dir/send/folder/nested" "$dir/receive"
  head -c 300000 /dev/urandom >"$dir/send/folder/nested/data.bin"
  printf '%s\n' "$name" >"$dir/send/folder/note.txt"

  # On Unix both programs take a chosen send code only from the environment.
  local sender_variable=AKESI_SECRET
  if [ "$sender" = "$croc" ]; then
    sender_variable=CROC_SECRET
  fi
  (cd "$dir/send" && env "$sender_variable=$code" timeout 120 "$sender" --relay "$relay" \
    --pass "$pass" --ignore-stdin send --no-local folder) >"$dir/send.log" 2>&1 &
  local sender_pid=$!
  sleep 2
  if ! env "$secret_variable=$code" timeout 120 "$receiver" --relay "$relay" --pass "$pass" \
    --ignore-stdin --yes --overwrite --out "$dir/receive" >"$dir/receive.log" 2>&1; then
    echo "== $name: receiver failed" >&2
    cat "$dir/send.log" "$dir/receive.log" >&2
    kill "$sender_pid" 2>/dev/null || true
    return 1
  fi
  if ! wait "$sender_pid"; then
    echo "== $name: sender failed" >&2
    cat "$dir/send.log" "$dir/receive.log" >&2
    return 1
  fi
  if ! diff -r "$dir/send/folder" "$dir/receive/folder"; then
    echo "== $name: received files differ" >&2
    return 1
  fi
  echo "== $name: ok"
}

"$akesi" --version
"$croc" --version

start_relay "$akesi"
transfer croc-to-akesi-via-akesi-relay "$croc" "$akesi" AKESI_SECRET 7351-acid-acorn-acre
transfer akesi-to-croc-via-akesi-relay "$akesi" "$croc" CROC_SECRET acorn-acre-afar
stop_relay

start_relay "$croc"
transfer akesi-to-akesi-via-croc-relay "$akesi" "$akesi" CROC_SECRET 4862-afar-acts-acid
transfer akesi-to-croc-via-croc-relay "$akesi" "$croc" CROC_SECRET acts-acid-acorn
transfer croc-to-akesi-via-croc-relay "$croc" "$akesi" AKESI_SECRET acre-afar-acts
stop_relay
