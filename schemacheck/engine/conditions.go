package engine

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// evalCondition compares the first value set against the second and returns an
// empty string on success or a human-readable reason on failure. Exists and
// Absent ignore the second set.
func evalCondition(cond Condition, first, second []string) string {
	switch cond {
	case CondExists:
		if len(first) == 0 {
			return "expected at least one value, found none"
		}
		// Present-but-empty is not existence: a key rendered with no value is
		// almost always a chart bug, and the ported suite relied on this.
		for _, v := range first {
			if strings.TrimSpace(v) == "" {
				return "value is present but empty"
			}
		}
		return ""
	case CondAbsent:
		if len(first) != 0 {
			return fmt.Sprintf("expected no value, found %v", sorted(first))
		}
		return ""
	case CondEqual:
		if !setEqual(first, second) {
			return "sets are not equal"
		}
		return ""
	case CondNotEqual:
		if setEqual(first, second) {
			return "sets are equal but must differ"
		}
		return ""
	case CondSubset:
		if missing := notIn(first, second); len(missing) > 0 {
			return fmt.Sprintf("values %v are not in the expected set", sorted(missing))
		}
		return ""
	case CondSuperset:
		if missing := notIn(second, first); len(missing) > 0 {
			return fmt.Sprintf("required values %v are missing", sorted(missing))
		}
		return ""
	case CondNoneOf:
		if hit := intersect(first, second); len(hit) > 0 {
			return fmt.Sprintf("values %v are present but forbidden", sorted(hit))
		}
		return ""
	case CondRegEX:
		return evalRegex(first, second)
	case CondRange:
		return evalRange(first, second)
	case CondLessThan, CondLessOrEqual, CondGreaterThan, CondGreaterOrEqual:
		return evalQuantityCompare(cond, first, second)
	case CondEachUnder:
		return evalEachUnder(first, second)
	case CondNoneHasSuffix:
		return evalNoneHasSuffix(first, second)
	case CondQuantityAtMost:
		return evalQuantityAtMost(first, second)
	case CondQuantityRange:
		return evalQuantityRange(first, second)
	case CondUnique:
		return evalUnique(first)
	default:
		return fmt.Sprintf("unknown condition %q", cond)
	}
}

// evalQuantityCompare compares every first value against the single limit in
// second, parsing both as Kubernetes quantities (so "256Mi" < "1Gi" works).
func evalQuantityCompare(cond Condition, first, second []string) string {
	if len(second) != 1 {
		return fmt.Sprintf("%s needs exactly one limit, got %v", cond, second)
	}
	limit, err := parseQuantity(second[0])
	if err != nil {
		return fmt.Sprintf("limit %q is not a quantity: %v", second[0], err)
	}
	if len(first) == 0 {
		return "no value to compare"
	}
	for _, v := range first {
		n, err := parseQuantity(v)
		if err != nil {
			return fmt.Sprintf("value %q is not a quantity: %v", v, err)
		}
		ok := false
		switch cond {
		case CondLessThan:
			ok = n < limit
		case CondLessOrEqual:
			ok = n <= limit
		case CondGreaterThan:
			ok = n > limit
		case CondGreaterOrEqual:
			ok = n >= limit
		}
		if !ok {
			return fmt.Sprintf("value %s fails %s %s", v, cond, second[0])
		}
	}
	return ""
}

// evalEachUnder asserts every first value is a path UNDER one of the second
// values. Containment is on path segments, not raw string prefix, so "/etc/foo"
// is not under "/etc/f". A trailing slash on the parent is ignored.
func evalEachUnder(first, parents []string) string {
	if len(parents) == 0 {
		return "EachUnder needs at least one parent path"
	}
	for _, v := range first {
		under := false
		for _, p := range parents {
			if p == "" {
				continue
			}
			if strings.HasPrefix(v, strings.TrimSuffix(p, "/")+"/") {
				under = true
				break
			}
		}
		if !under {
			return fmt.Sprintf("%q is not under any of %v", v, sorted(parents))
		}
	}
	return ""
}

func evalNoneHasSuffix(first, suffixes []string) string {
	for _, v := range first {
		for _, s := range suffixes {
			if s != "" && strings.HasSuffix(v, s) {
				return fmt.Sprintf("%q ends with the forbidden suffix %q", v, s)
			}
		}
	}
	return ""
}

// evalQuantityAtMost is PAIRWISE: first[i] must be at most second[i]. That is
// what the ported checks mean by "requests must not exceed limits" - the two
// sets line up element by element, and comparing them as sets would be wrong.
func evalQuantityAtMost(first, second []string) string {
	if len(first) != len(second) {
		return fmt.Sprintf("QuantityAtMost needs matching counts: first=%v second=%v",
			sorted(first), sorted(second))
	}
	if len(first) == 0 {
		return "no value to compare"
	}
	for i := range first {
		l, err1 := parseQuantity(first[i])
		r, err2 := parseQuantity(second[i])
		if err1 != nil || err2 != nil {
			return fmt.Sprintf("quantities %q / %q are not parseable", first[i], second[i])
		}
		if l > r {
			return fmt.Sprintf("%s exceeds %s", first[i], second[i])
		}
	}
	return ""
}

func evalQuantityRange(first, bounds []string) string {
	if len(bounds) != 2 {
		return fmt.Sprintf("QuantityRange needs exactly two bounds [min, max], got %v", bounds)
	}
	lo, err1 := parseQuantity(bounds[0])
	hi, err2 := parseQuantity(bounds[1])
	if err1 != nil || err2 != nil {
		return fmt.Sprintf("QuantityRange bounds %v are not valid quantities", bounds)
	}
	if lo > hi {
		lo, hi = hi, lo
	}
	if len(first) == 0 {
		return "no value to range-check"
	}
	for _, v := range first {
		q, err := parseQuantity(v)
		if err != nil {
			return fmt.Sprintf("value %q is not a valid quantity", v)
		}
		if q < lo || q > hi {
			return fmt.Sprintf("value %s is outside [%s, %s]", v, bounds[0], bounds[1])
		}
	}
	return ""
}

func evalUnique(first []string) string {
	seen := make(map[string]bool, len(first))
	for _, v := range first {
		if seen[v] {
			return fmt.Sprintf("%q appears more than once in %v", v, sorted(first))
		}
		seen[v] = true
	}
	return ""
}

func evalRegex(first, patterns []string) string {
	if len(patterns) == 0 {
		return "RegEX needs at least one pattern in the expected set"
	}
	for _, v := range first {
		matched := false
		for _, p := range patterns {
			re, err := compileRegex(p)
			if err != nil {
				return fmt.Sprintf("invalid pattern %q: %v", p, err)
			}
			if re.MatchString(v) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Sprintf("value %q matches none of %v", v, patterns)
		}
	}
	return ""
}

func evalRange(first, bounds []string) string {
	if len(bounds) != 2 {
		return fmt.Sprintf("Range needs exactly two bounds [min, max], got %v", bounds)
	}
	lo, err1 := strconv.ParseFloat(bounds[0], 64)
	hi, err2 := strconv.ParseFloat(bounds[1], 64)
	if err1 != nil || err2 != nil {
		return fmt.Sprintf("Range bounds %v are not numeric", bounds)
	}
	if lo > hi {
		lo, hi = hi, lo
	}
	for _, v := range first {
		n, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Sprintf("value %q is not numeric", v)
		}
		if n < lo || n > hi {
			return fmt.Sprintf("value %s is outside [%s, %s]", v, bounds[0], bounds[1])
		}
	}
	if len(first) == 0 {
		return "no value to range-check"
	}
	return ""
}

// --- set helpers (order-independent) ---------------------------------------

func setEqual(a, b []string) bool {
	return len(notIn(a, b)) == 0 && len(notIn(b, a)) == 0
}

// notIn returns the members of a that are not present in b.
func notIn(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, v := range b {
		set[v] = true
	}
	var out []string
	for _, v := range a {
		if !set[v] {
			out = append(out, v)
		}
	}
	return out
}

func intersect(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, v := range b {
		set[v] = true
	}
	var out []string
	for _, v := range a {
		if set[v] {
			out = append(out, v)
		}
	}
	return out
}

func sorted(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func joinSet(in []string) string { return "[" + strings.Join(sorted(in), ", ") + "]" }
