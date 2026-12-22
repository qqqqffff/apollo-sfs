# shellcheck shell=bash
# Unit tests for manager.sh's .env step: `auto` catalog entries (secrets shared
# with sub-applications) are generated silently, never prompted, and never
# overwritten.

_env_fixture() {   # _env_fixture [extra line…] — a complete .env (every required var set)
  local d; d="$(mktemp -d)"; FIXTURES="$d"; FIXTURES_STRICT=0
  # shellcheck source=/dev/null
  source "$APOLLO_ROOT/scripts/deploy/lib/manager.sh"
  local name req
  : >"$d/dotenv"
  while IFS='|' read -r name req _; do
    [[ "$req" == required ]] && printf "%s='x'\n" "$name" >>"$d/dotenv"
  done < <(_mgr_catalog_lines)
  printf '%s\n' "$@" >>"$d/dotenv"
  printf 'REGISTRY=x\n' >>"$d/dotenv"
}

test_auto_secret_is_generated_without_a_prompt() {
  _env_fixture
  _mgr_env_step >/dev/null 2>&1 </dev/null || return 1
  local out; out="$(find "$TEST_SANDBOX" -name .env -o -name dotenv 2>/dev/null | head -n1)"
  [[ -n "$out" ]] || { echo "no .env written in the sandbox"; return 1; }
  grep -Eq "^HANDOFF_BUDJIT_SECRET='[0-9a-f]{64}'$" "$out" || { echo "secret missing or malformed"; return 1; }
}

test_auto_secret_is_kept_when_present() {
  _env_fixture "HANDOFF_BUDJIT_SECRET='already-set-0123456789abcdef0123456789abcdef'"
  local out; out="$(_mgr_env_step 2>&1 </dev/null)"
  grep -q "has every required value" <<<"$out" || { echo "expected nothing to be added, got: $out"; return 1; }
}
