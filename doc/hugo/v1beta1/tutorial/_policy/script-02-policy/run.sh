#! /bin/bash
# run.sh pass|fail NAME runs NAME.sh, which has to pass or to fail, and compares
# what it prints with NAME.txt.
set -uo pipefail
dir="$(dirname "$0")"
out="$dir/$2.txt"
got="$(bash -uo pipefail "$dir/$2.sh" 2>&1)" && status=pass || status=fail
# Leave out how long each step took.
got="$(sed -E 's/,? in [0-9.]+(ns|µs|ms|s)$//' <<<"$got")"
if [[ $status != "$1" ]]; then
  echo "$2.sh: want $1, got $status:"
  echo "$got"
  exit 1
fi
if [[ -n ${HOLOS_UPDATE_SCRIPTS:-} ]]; then
  if [[ -n $got ]]; then echo "$got" > "$out"; else rm -f "$out"; fi
elif [[ -n $got ]]; then
  # An error names the line of the Go code, which moves.
  lines='s/\.go:[0-9]+:/.go:N:/'
  diff -u <(sed -E "$lines" "$out") <(sed -E "$lines" <<<"$got")
elif [[ -e $out ]]; then
  echo "$2.sh: printed nothing, want $out"
  exit 1
fi
