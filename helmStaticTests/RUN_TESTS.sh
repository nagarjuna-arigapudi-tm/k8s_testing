#!/bin/bash
#
# Usage: ./RUN_TESTS.sh [platform] [pattern] [--chart <path>]
#
#   platform  openshift (default) | kubernetes   -> HELM_TEST_PLATFORM
#             Selects which checks run. A check with `platform:` in tests.yml
#             runs only on that platform; one without runs on both. The default
#             lives in config.yml (`platform:`); this overrides it.
#
#   pattern   optional -run filter, e.g.
#               TestSuite/explicit                     every explicit check
#               TestSuite/guardrail                    every guardrail
#               TestSuite/explicit/Dp_ContainerImage   one check
#               'TestSuite/explicit/Ss_.*'             every StatefulSet check
#
#   --chart <path>   validate a different chart (-> HELM_TEST_CHART). The
#             default is config.yml's chartPath.
#
# There is no per-kind knob: kinds are not expanded any more. Every per-kind
# check is written out explicitly in tests.yml with the Dp_/Ss_/Ds_ notation,
# so a kind is selected with an ordinary -run pattern (see above).
#
# Examples:
#   ./RUN_TESTS.sh                              # openshift, everything
#   ./RUN_TESTS.sh kubernetes                   # skips the openshift-only checks
#   ./RUN_TESTS.sh openshift TestSuite/guardrail
#
# Expected result on openshift against the bundled sample chart:
#   245 checks: 238 passed, 7 failed, 0 skipped
#   The 7 reds are deliberate - the 3 CredentialsPathIsMounted copies flag a
#   real chart defect, and the 4 guardrails encode limits this sample chart
#   violates on purpose. A fully green run would mean something had stopped
#   being checked.
#
#   The trailing "exit status 1" is NOT an abort: it is go test echoing the test
#   binary's exit code, and 1 means "finished, something failed". A real crash
#   prints a panic and "exit status 2". Gate scripts on $?, not on that line.
#
# Extra env knobs: HELM_TEST_LOG_LEVEL (silent|error|warn|info|debug, also
# settable as `logLevel:` in config.yml), HELM_TEST_VALUES (colon-separated
# values files) + HELM_TEST_VALUES_ONLY, HELM_TEST_CHART, and
# HELM_TEST_SUITE / _STANDARDS / _GUARDRAILS / _CONFIG to point at other files.

set -euo pipefail
cd "$(dirname "$0")"

PLATFORM=""
PATTERN=""
while [ $# -gt 0 ]; do
  case "$1" in
    --chart)
      shift
      [ $# -gt 0 ] || { echo "--chart needs a path" >&2; exit 2; }
      export HELM_TEST_CHART="$1"
      ;;
    --help|-h)
      sed -n '2,44p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    openshift|kubernetes)
      PLATFORM="$1"
      ;;
    *)
      PATTERN="$1"
      ;;
  esac
  shift
done

[ -n "$PLATFORM" ] && export HELM_TEST_PLATFORM="$PLATFORM"

if [ -n "$PATTERN" ]; then
  exec go test -count=1 -run "$PATTERN"
fi
exec go test -count=1
