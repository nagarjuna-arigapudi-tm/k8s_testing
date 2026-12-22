package engine

import "regexp"

// compileRegex is the single place regex patterns are compiled, so behavior is
// consistent between schema-time checks and run-time evaluation.
func compileRegex(pattern string) (*regexp.Regexp, error) { return regexp.Compile(pattern) }

// coerceList turns a scalar or list YAML value into a set of strings.
func coerceList(v interface{}) []string {
	if list, ok := v.([]interface{}); ok {
		out := make([]string, 0, len(list))
		for _, e := range list {
			out = append(out, stringify(normalize(e)))
		}
		return out
	}
	return []string{stringify(normalize(v))}
}
