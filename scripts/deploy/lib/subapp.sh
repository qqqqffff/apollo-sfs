# shellcheck shell=bash
# ─────────────────────────────────────────────────────────────────────────────
# lib/subapp.sh — sub-applications: separate repositories, checked out beside
# this one, that run on the same manager (own Swarm stack, own database, own
# subdomain) and are deployed with `./deploy.sh subapp NAME COMMAND`.
#
# A sub-application provides deploy/apollo-subapp.sh, which defines:
#   SUBAPP_NAME=name            on a line of its own ([a-z][a-z0-9-]*)
#   SUBAPP_TITLE="…"            shown in menus
#   subapp_run [COMMAND [ARGS…]]  does the work; no command: offer a choice
#   subapp_drift                read-only "SEVERITY|AREA|MESSAGE" lines
# It may use every helper of these libraries and must follow the same rules
# (mutations through `run`/`write_file`, reads through `probe`), so --test holds.
# Nothing here knows about any particular sub-application.
# ─────────────────────────────────────────────────────────────────────────────

# subapp_list — "NAME|FILE" per sub-application found beside this repository.
subapp_list() {
  local dir="${APOLLO_SUBAPPS_DIR:-$(dirname "$APOLLO_ROOT")}" file name owner
  for file in "$dir"/*/deploy/apollo-subapp.sh; do
    [[ -f "$file" ]] || continue
    # This file runs as root: only accept what the repository owner controls.
    owner="$(stat -c %U "$file")"
    if [[ "$owner" != "$REPO_OWNER" && "$owner" != root ]] || [[ -n "$(find "$file" -perm -o+w)" ]]; then
      log_warn "ignored $file (it must belong to $REPO_OWNER and not be world-writable)"
      continue
    fi
    name="$(sed -n 's/^SUBAPP_NAME=\([a-z][a-z0-9-]*\)$/\1/p' "$file" | head -n1)"
    [[ -n "$name" ]] && printf '%s|%s\n' "$name" "$file"
  done
  return 0
}

# subapp_main [NAME [COMMAND [ARGS…]]]
subapp_main() {
  local name="${1:-}" found file; shift || true
  if [[ "$(node_role)" != manager ]]; then
    log_error "Sub-applications run on the manager; this node is not one (or not deployed yet)."
    return 1
  fi
  found="$(subapp_list)"
  if [[ -z "$found" ]]; then
    log_error "No sub-application found: check its repository out beside $APOLLO_ROOT (or set APOLLO_SUBAPPS_DIR)."
    return 1
  fi
  if [[ -z "$name" ]]; then
    local -a opts=()
    while IFS='|' read -r name file; do opts+=("$name=$name ($file)"); done <<<"$found"
    select_one name "Which sub-application?" "${opts[@]}"
  fi
  file="$(awk -F'|' -v n="$name" '$1 == n { print $2; exit }' <<<"$found")"
  if [[ -z "$file" ]]; then
    log_error "Unknown sub-application '$name'. Found: $(cut -d'|' -f1 <<<"$found" | paste -sd' ' -)"
    return 2
  fi
  # shellcheck disable=SC1090
  source "$file"
  subapp_run "$@"
}

# drift_subapps — update drift lines, each sub-application in its own subshell.
drift_subapps() {
  [[ "$(node_role)" == manager ]] || return 0
  local name file
  while IFS='|' read -r name file; do
    [[ -n "$name" ]] || continue
    # shellcheck disable=SC1090
    ( source "$file" && subapp_drift ) </dev/null || echo "warn|$name|its status could not be read"
  done < <(subapp_list)
  return 0
}
