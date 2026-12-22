package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// Values files under `render:` in the suite file.
// ===============================================
//
// Two keys declare them, and both accept EITHER one path or a list of paths:
//
//	valuesPath:  ['./Values', './DevValues']    # list
//	valuesPath:  ./Values                       # single, same thing
//	valuesFiles: [./base.yaml, ./overlay.yaml]  # the original key, still valid
//
// PRECEDENCE. Every declared file is passed to `helm template` as a separate
// -f flag, in declaration order, so helm's own rule applies: THE LAST FILE
// WINS. In the example above a key set by both ./Values and ./DevValues takes
// its value from ./DevValues. `set:` entries become --set and still beat every
// values file, which is also helm's rule.
//
// When both keys are present the order is valuesFiles first, then valuesPath -
// so valuesPath still wins the tie. They are one knob; declaring both is legal
// but there is rarely a reason to.
//
// RESOLUTION. Each entry names exactly ONE place - there is no search path:
//
//	<relative>     THE KIT DIRECTORY (where tests/standards/guardrails/config live)
//	<absolute>     exactly that
//	chart:<path>   under the chart root, stated explicitly
//
// A fallback would mean the file actually used depends on which directories
// happen to contain a matching name, so one config could render different values
// in two environments and report confidently in both. ".yaml"/".yml" are appended
// if the name as written is not a readable file, and an exact match always wins.
//
// MISSING FILES. Existence is checked BEFORE helm is invoked, and a file that
// does not exist is NOT fatal: it is logged and skipped, and the render carries
// on with the files that do exist. helm is never handed a missing -f.
//
// The one hard stop: if values files were declared and NOT ONE of them exists,
// the run fails instead of quietly rendering the chart's own defaults - that
// would test something nobody asked for and call it green. Declaring no values
// files at all is a different thing entirely, and perfectly normal: it means
// "render the chart defaults", and it proceeds.

// StringList is a YAML string-or-list-of-strings. A bare scalar is read as a
// one-element list so `valuesPath: ./Values` and `valuesPath: [./Values]` mean
// the same thing.
type StringList []string

// UnmarshalYAML accepts a scalar or a sequence.
func (l *StringList) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		*l = StringList{s}
		return nil
	case yaml.SequenceNode:
		var ss []string
		if err := n.Decode(&ss); err != nil {
			return err
		}
		*l = StringList(ss)
		return nil
	default:
		return fmt.Errorf("line %d: expected a path or a list of paths", n.Line)
	}
}

// ValuesList is every values file the render declares, in the order helm will
// receive them: valuesFiles first, then valuesPath. Later entries override
// earlier ones.
func (rc RenderConfig) ValuesList() []string {
	out := make([]string, 0, len(rc.ValuesFiles)+len(rc.ValuesPath))
	out = append(out, rc.ValuesFiles...)
	out = append(out, rc.ValuesPath...)
	return out
}

// ResolveValues resolves every declared values file against baseDir (the
// directory of the suite file), preserving order.
//
// A file that does not exist is skipped and described in `missing` - it is the
// caller's job to log those and carry on. The error is reserved for the one
// case that must stop the run: values files were declared and NONE of them
// resolved. No values files declared at all is not an error.
func (rc RenderConfig) ResolveValues(baseDir string) (found, missing []string, err error) {
	list := rc.ValuesList()
	found = make([]string, 0, len(list))
	chartDir := rc.ResolvedChartPath(baseDir)

	// NOTHING DECLARED -> the chart's own values file, named explicitly.
	//
	// helm would apply values.yaml on its own, so for that case this only makes
	// the audit say WHICH file was used instead of "chart defaults". The reason
	// it is worth doing is values.YML: helm's automatic load is values.yaml
	// ONLY, so a chart that spells it .yml renders with no values at all and
	// every check then measures an empty chart. Naming the file closes that.
	//
	// A chart with neither is legitimate - it renders from template defaults -
	// so this is not an error, it just adds no -f.
	if len(list) == 0 {
		if hit, _ := lookUnder(chartDir, "values.yaml"); hit != "" {
			return []string{hit}, nil, nil
		}
		if hit, _ := lookUnder(chartDir, "values.yml"); hit != "" {
			return []string{hit}, nil, nil
		}
		return nil, nil, nil
	}
	for _, v := range list {
		p, e := resolveValuesFile(v, baseDir, chartDir)
		if e != nil {
			missing = append(missing, e.Error())
			continue
		}
		found = append(found, p)
	}
	if len(list) > 0 && len(found) == 0 {
		return nil, missing, fmt.Errorf(
			"none of the %d declared values file(s) exist, so there is nothing to render against:\n  %s",
			len(list), strings.Join(missing, "\n  "))
	}
	return found, missing, nil
}

// ChartPrefix marks a values file as living INSIDE the chart rather than beside
// the suite file.
//
//	valuesPath: [chart:ci/values-ha.yaml]
//
// A chart's own ci/ values files move with the chart. Writing them relative to
// the suite ("../my-app-chart/ci/values-ha.yaml") silently breaks the moment the
// kit is copied into a build workspace and the chart lives elsewhere - the file
// is simply not found. This prefix says "relative to whatever chart we are
// actually rendering", so HELM_TEST_CHART relocates them too.
const ChartPrefix = "chart:"

// resolveValuesFile finds one values file. There is no search path and no
// fallback - each form names exactly ONE place to look:
//
//	<relative>     THE KIT DIRECTORY, beside tests/standards/guardrails/config
//	<absolute>     exactly that, nothing else
//	chart:<path>   under the chart root, stated explicitly
//
// WHY THERE IS NO FALLBACK. Until 2026-07-31 a relative name was tried beside
// the kit and THEN under the chart root. That is a search path, and a search
// path means the file that gets used depends on which directories happen to
// contain a matching name - so the same config can render different values in
// two environments and report confidently either way. A values file silently
// read from somewhere you did not mean is indistinguishable from a chart bug,
// and it is worse in an air-gapped build where you cannot easily inspect what
// was picked. One name, one location.
//
// Each root is tried as written and then with ".yaml" and ".yml" appended, so
// `./Values` finds `Values.yaml`. An exact match always beats an extension
// guess, so that convenience cannot shadow a file that exists.
//
// When a relative name is not in the kit but DOES exist under the chart, the
// error says so and names the two ways to ask for it - the fix is one edit
// rather than a hunt.
func resolveValuesFile(v, baseDir, chartDir string) (string, error) {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return "", fmt.Errorf("values file entry is empty")
	}

	var root string
	explicitChart := false
	if rest := strings.TrimPrefix(raw, ChartPrefix); rest != raw {
		raw = strings.TrimSpace(rest)
		if raw == "" {
			return "", fmt.Errorf("values file entry is just %q with no path after it", ChartPrefix)
		}
		root, explicitChart = chartDir, true
	} else if filepath.IsAbs(raw) {
		root = ""
	} else {
		root = baseDir
	}

	if hit, tried := lookUnder(root, raw); hit != "" {
		return hit, nil
	} else if explicitChart || filepath.IsAbs(raw) {
		return "", fmt.Errorf("values file %q not found (tried: %s)", v, strings.Join(tried, ", "))
	} else {
		// Relative and missing from the kit. If the chart has it, say so.
		if inChart, _ := lookUnder(chartDir, raw); inChart != "" {
			return "", fmt.Errorf(
				"values file %q is not in the kit directory (tried: %s), but it EXISTS under the chart at %s.\n"+
					"    Values files are read from the kit directory only. To use the chart's copy, write "+
					"\"%s%s\" or an absolute path",
				v, strings.Join(tried, ", "), inChart, ChartPrefix, raw)
		}
		return "", fmt.Errorf("values file %q not found in the kit directory (tried: %s)", v, strings.Join(tried, ", "))
	}
}

// lookUnder tries base as written, then with .yaml and .yml appended.
func lookUnder(root, raw string) (found string, tried []string) {
	base := raw
	if root != "" {
		base = filepath.Join(root, raw)
	}
	tried = []string{base}
	if ext := filepath.Ext(base); ext != ".yaml" && ext != ".yml" {
		tried = append(tried, base+".yaml", base+".yml")
	}
	for _, c := range tried {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, tried
		}
	}
	return "", tried
}

// ValuesEnv names values files at RUN TIME, without editing tests.yaml:
//
//	HELM_TEST_VALUES=./dev.yaml:./region.yaml go test
//
// Entries are separated by the OS path-list separator (":" on unix) and applied
// in order, so the LAST one wins - the same rule as `valuesPath`.
//
// It REPLACES the suite-wide list rather than appending to it. An env var that
// silently layers on top of a file makes "what did this render with" a question
// you have to reason about; replacing makes the variable the answer. Per-test
// `valuesPath` still applies on top, because that is per-test.
const ValuesEnv = "HELM_TEST_VALUES"

// splitValuesEnv splits the variable, keeping the "chart:" prefix intact.
//
// The prefix ends in a colon and the separator IS a colon, so a naive split
// turns "chart:ci/values-ha.yaml" into "chart" + "ci/values-ha.yaml" - two
// entries, both wrong, and the first would be reported as a missing file rather
// than as bad syntax. Re-joining a bare "chart" with the fragment after it is
// the whole fix.
func splitValuesEnv(v string) []string {
	sep := string(os.PathListSeparator)
	parts := strings.Split(v, sep)
	var out []string
	for i := 0; i < len(parts); i++ {
		p := strings.TrimSpace(parts[i])
		if p == "" {
			continue
		}
		if p == strings.TrimSuffix(ChartPrefix, ":") && i+1 < len(parts) {
			out = append(out, ChartPrefix+strings.TrimSpace(parts[i+1]))
			i++
			continue
		}
		out = append(out, p)
	}
	return out
}

// ValuesOnlyEnv makes the values files AUTHORITATIVE for the run, by dropping
// the suite-wide `set:` block:
//
//	HELM_TEST_VALUES=./dev.yaml:./region.yaml HELM_TEST_VALUES_ONLY=1 go test
//
// Without it, naming values files at run time often appears to do nothing, and
// for a reason that is helm's and not obvious: `set:` becomes --set, and --set
// beats every -f. The suite pins replicaCount in `set:`, so a values file that
// changes replicaCount is applied and then overridden. This is the run-time
// twin of a test's `valuesFilesOnly`.
//
// Keys named in `render.alwaysSet` survive, because they select WHICH object
// renders (workload.kind) rather than a value under test - dropping those would
// render a different object and every check would look for something that is
// not there.
const ValuesOnlyEnv = "HELM_TEST_VALUES_ONLY"

func envIsTrue(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// applyValuesOnly drops the suite-wide `set:` when either the env var or
// config.yaml asks for it, keeping the alwaysSet keys.
func (rc *RenderConfig) applyValuesOnly(fromConfig bool) {
	if !fromConfig && !envIsTrue(ValuesOnlyEnv) {
		return
	}
	kept := map[string]string{}
	for _, k := range rc.AlwaysSet {
		if v, ok := rc.Set[k]; ok {
			kept[k] = v
		}
	}
	rc.Set = kept
}

// ApplyValuesSources settles which values files the run uses, from the three
// places they can be named. Each level REPLACES the one below rather than
// layering on it, so "which files rendered" has one answer you can point at
// instead of a sum to work out across three files:
//
//  1. HELM_TEST_VALUES         command line, wins
//  2. config.yaml valuesFiles  run-time control
//  3. tests.yaml render.valuesPath / valuesFiles   the suite's own default
//
// Within whichever list is chosen the order is helm's: each file becomes its own
// -f, applied left to right, so where the same key appears in more than one file
// THE LAST FILE WINS.
//
// Call once, after both the suite and the config are loaded.
func (rc *RenderConfig) ApplyValuesSources(configValues StringList, configValuesOnly bool) {
	if v := os.Getenv(ValuesEnv); strings.TrimSpace(v) != "" {
		rc.ValuesFiles = nil
		rc.ValuesPath = StringList(splitValuesEnv(v))
	} else if len(configValues) > 0 {
		rc.ValuesFiles = nil
		rc.ValuesPath = append(StringList{}, configValues...)
	}
	rc.applyValuesOnly(configValuesOnly)
}
