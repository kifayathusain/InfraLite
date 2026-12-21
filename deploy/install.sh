#!/usr/bin/env bash
# Runs on an explicitly selected host/context. Dry-run is the safe default.
set -euo pipefail
image=""
project="infralite"
context=""
apply=false
local_mode=false
while (($#)); do
  case "$1" in
    --image) image="${2:?Missing image}"; shift 2 ;;
    --project) project="${2:?Missing project}"; shift 2 ;;
    --context) context="${2:?Missing context}"; shift 2 ;;
    --local) local_mode=true; shift ;;
    --dry-run) apply=false; shift ;;
    --apply) apply=true; shift ;;
    *) printf 'Unknown option: %s\n' "$1" >&2; exit 2 ;;
  esac
done
[[ "$image" =~ ^ghcr\.io/[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._/-]*(:v[0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9._-]*|@sha256:[a-f0-9]{64})$ ]] || { echo "Provide an explicit versioned GHCR image or digest." >&2; exit 2; }
[[ "$project" =~ ^[a-z0-9][a-z0-9_-]{0,62}$ ]] || { echo "Invalid project name." >&2; exit 2; }
if [[ -n "$context" && ! "$context" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$ ]]; then echo "Invalid context name." >&2; exit 2; fi
root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
export INFRALITE_IMAGE="$image"
args=(docker)
if [[ -n "$context" ]]; then args+=(--context "$context"); fi
args+=(compose -p "$project" -f "$root/compose.release.yaml")
if "$local_mode"; then
  [[ "${INFRALITE_DOCKER_GID:-}" =~ ^[0-9]+$ ]] || { echo "Set INFRALITE_DOCKER_GID for local mode." >&2; exit 2; }
  args+=(-f "$root/compose.local.yaml")
fi
printf 'Selected image: %s\n' "$image"
printf 'Plan: '; printf '%q ' "${args[@]}" config --quiet; printf '\n'
printf 'Plan: '; printf '%q ' "${args[@]}" pull infralite; printf '\n'
printf 'Plan: '; printf '%q ' "${args[@]}" up -d --no-deps infralite; printf '\n'
if ! "$apply"; then echo "Dry run: no host or Docker changes."; exit 0; fi
[[ -n "$context" ]] || { echo "Explicit --context is required for apply." >&2; exit 2; }
"${args[@]}" config --quiet
"${args[@]}" pull infralite
"${args[@]}" up -d --no-deps infralite
