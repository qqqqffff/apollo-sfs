# shellcheck shell=bash
# 40-subapp — `subapp`: a sibling repository's deploy/apollo-subapp.sh is found
# and run with these libraries, on the manager only.

SA_DIR="$T_WS/demo-app"
sa_setup() {
  mkdir -p "$SA_DIR/deploy"
  cat >"$SA_DIR/deploy/apollo-subapp.sh" <<'SUB'
SUBAPP_NAME=demo
SUBAPP_TITLE="Demo"
subapp_run() { echo "demo got: $*"; run -- docker stack deploy -c demo.yml demo; }
subapp_drift() { echo "ok|demo|fine"; }
SUB
  chmod -R a+rX "$SA_DIR"
}
sa_cleanup() { rm -rf "$SA_DIR"; }
sa_fx() { local d="$T_WS/fx-40"; rm -rf "$d"; mkdir -p "$d"; cp -a "$HARNESS_DIR/fixtures/38-manager-rename/." "$d/"; chmod -R a+rX "$d"; printf '%s' "$d"; }
sa_no_answers() { local f; f="$(mktemp "$T_WS/answers.XXXXXX")"; chmod 0644 "$f"; printf '%s' "$f"; }

sa_runs() {
  local fx; fx="$(sa_fx)"; sa_setup
  t_run "$fx" "$(sa_no_answers)" -- --test --node-json "$fx/manager-node.json" subapp demo deploy now
  t_assert_rc 0; t_assert_hermetic
  t_assert_out_contains "demo got: deploy now"
  t_assert_out_contains "would run: docker stack deploy -c demo.yml demo"
  t_run "$fx" "$(sa_no_answers)" -- --test --node-json "$fx/manager-node.json" subapp nope deploy
  t_assert_rc 2
  t_assert_out_contains "Unknown sub-application 'nope'. Found: demo"
  sa_cleanup
}
sa_refuses_world_writable() {
  local fx; fx="$(sa_fx)"; sa_setup
  chmod o+w "$SA_DIR/deploy/apollo-subapp.sh"
  t_run "$fx" "$(sa_no_answers)" -- --test --node-json "$fx/manager-node.json" subapp demo deploy
  t_assert_rc 1
  t_assert_out_contains "not be world-writable"
  t_assert_out_not_contains "demo got"
  sa_cleanup
}
sa_manager_only() {
  sa_setup
  t_run "$(sa_fx)" "$(sa_no_answers)" -- --test subapp demo deploy
  t_assert_rc 1; t_assert_out_contains "Sub-applications run on the manager"
  sa_cleanup
}
sa_drift() {
  local fx; fx="$(sa_fx)"; sa_setup
  t_run "$fx" "$(sa_no_answers)" -- --test --node-json "$fx/manager-node.json" _step update_step_drift
  t_assert_out_matches 'demo +ok +fine'
  sa_cleanup
}

t_scenario "subapp: runs a sibling repository's script; unknown names are refused" sa_runs
t_scenario "subapp: a world-writable script is never run as root" sa_refuses_world_writable
t_scenario "subapp: refused on a node that is not the manager" sa_manager_only
t_scenario "subapp: listed in the update drift report" sa_drift
