#!/bin/bash
#
# Usage: ./RUN_TESTS.sh [platform] [workload] [pattern]
#
#   platform  openshift (default) | kubernetes   -> HELM_TEST_PLATFORM
#             Selects which checks run. A check with `platform:` in tests.yaml
#             runs only on that platform; one without runs on both. The default
#             lives in schemacheck/config.yaml (`platform:`); this overrides it.
#
#   kind      omitted (default) | Deployment | StatefulSet | DaemonSet
#             OMIT IT to run EVERY kind declared in config.yaml's
#             `context.kinds:` - which is the point: charts deploy several kinds
#             and each gets its own verdict (ContainerImage/StatefulSet).
#             Name one to collapse the run to that kind (-> HELM_TEST_KIND),
#             which is useful for isolating a failure but checks less.
#
#   pattern   optional -run filter, e.g.
#               TestSuite/explicit                    every explicit check
#               TestSuite/guardrail                   every guardrail
#               TestSuite/explicit/ContainerImage     one check
#
# Examples:
#   ./RUN_TESTS.sh                              # openshift, Deployment
#   ./RUN_TESTS.sh kubernetes                   # skips the openshift-only checks
#   ./RUN_TESTS.sh openshift StatefulSet        # same checks, StatefulSet chart
#   ./RUN_TESTS.sh openshift Deployment TestSuite/guardrail
#
# Expected result on openshift/Deployment:
#   132 checks: 127 passed, 5 failed, 0 skipped
#   The 5 reds are deliberate - CredentialsPathIsMounted is a real chart defect,
#   and the 4 guardrails encode limits this sample chart violates on purpose.
#
#   The trailing "exit status 1" is NOT an abort: it is go test echoing the test
#   binary's exit code, and 1 means "finished, something failed". A real crash
#   prints a panic and "exit status 2". Gate scripts on $?, not on that line.
#
# Extra env knobs: HELM_TEST_LOG_LEVEL (silent|error|warn|info|debug, also
# settable as `logLevel:` in config.yaml), HELM_TEST_VALUES (colon-separated
# values files) + HELM_TEST_VALUES_ONLY, HELM_TEST_CHART, and
# HELM_TEST_SUITE / _STANDARDS / _GUARDRAILS / _CONFIG to point at other files.
#
# There are four data files: tests.yaml, standards.yaml, guardrails.yaml and
# config.yaml. config.yaml also carries the template `context:`, including the
# `kinds:` map that decides which manifest kinds the checks are expanded across.
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEST_DIR="$SCRIPT_DIR/schemacheck"

CHART=""
if [ "${1:-}" = "--chart" ]; then
  CHART=${2:-}
  [ -z "$CHART" ] && { echo "error: --chart needs a directory" >&2; exit 2; }
  [ -d "$CHART" ] || { echo "error: --chart $CHART is not a directory" >&2; exit 2; }
  shift 2
fi

PLATFORM=${1:-openshift}
WORKLOAD=${2:-}
TEST_PATTERN=${3:-}

case "$PLATFORM" in
  openshift|kubernetes) ;;
  *) echo "error: platform must be openshift or kubernetes, got: $PLATFORM" >&2; exit 2 ;;
esac

case "$WORKLOAD" in
  ""|Deployment|StatefulSet|DaemonSet) ;;
  *) echo "error: kind must be Deployment, StatefulSet or DaemonSet, got: $WORKLOAD" >&2; exit 2 ;;
esac

export HELM_TEST_PLATFORM="$PLATFORM"

# --chart wins over config.yaml's chartPath for this run only. Exported only
# when given, so config.yaml stays in charge by default.
if [ -n "$CHART" ]; then
  case "$CHART" in
    /*) export HELM_TEST_CHART="$CHART" ;;
    # Relative paths are given relative to the CALLER's cwd, but the tests run
    # from schemacheck/ - resolve now so "--chart ../foo" means what it looks
    # like rather than silently pointing one level off.
    *)  export HELM_TEST_CHART="$(cd "$CHART" && pwd)" ;;
  esac
fi

# The kinds live in config.yaml under `context.kinds:`. HELM_TEST_KIND collapses
# the run to ONE of them - exported only when asked for, so the default run
# covers every declared kind rather than silently narrowing to one.
[ -n "$WORKLOAD" ] && export HELM_TEST_KIND="$WORKLOAD"

cd "$TEST_DIR"

echo "platform : $PLATFORM"
echo "kind     : ${WORKLOAD:-all declared in context.kinds}"
[ -n "$TEST_PATTERN" ] && echo "pattern  : $TEST_PATTERN"
echo

# No package argument on purpose: `go test ./...` BUFFERS a passing package's
# output, which would swallow the run summary and any WARNING lines.
# A narrow `only:` in config.yaml selects a few checks - and that also disables
# the checks the MUTATION tests assert on, so they would all report NOT CAUGHT.
# That is correct behaviour and a confusing way to discover it, so when `only:`
# is in force and no pattern was given, restrict the run to the suite itself and
# say so.
CONFIG_FILE="${HELM_TEST_CONFIG:-$TEST_DIR/config.yaml}"
if [ -z "$TEST_PATTERN" ] && [ -f "$CONFIG_FILE" ] \
   && grep -qE '^only:[[:space:]]*$' "$CONFIG_FILE"; then
  TEST_PATTERN="TestSuite"
  echo "note     : config.yaml has a non-empty 'only:' - running $TEST_PATTERN only."
  echo "           (mutation tests need the checks they assert on to be enabled)"
  echo
fi

TEST_CMD=(go test -timeout 10m -count=1)
[ -n "$TEST_PATTERN" ] && TEST_CMD+=(-run "$TEST_PATTERN")

"${TEST_CMD[@]}"
