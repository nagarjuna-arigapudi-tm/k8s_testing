package engine

import (
	"fmt"
	"strconv"
	"strings"
)

// parseQuantity turns a Kubernetes-style quantity into a comparable float in a
// canonical unit (cores for CPU, bytes for memory). It is intentionally small -
// enough for the suffixes charts actually use - so the package stays dependency
// free.
//
//	"250m" -> 0.25      "1"   -> 1        (CPU cores)
//	"64Mi" -> 67108864  "128M"-> 128e6    (memory bytes)
func parseQuantity(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty quantity")
	}
	binary := map[string]float64{"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40, "Pi": 1 << 50}
	decimal := map[string]float64{"k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "P": 1e15}

	for suf, mul := range binary {
		if strings.HasSuffix(s, suf) {
			return parseNum(strings.TrimSuffix(s, suf), mul)
		}
	}
	if strings.HasSuffix(s, "m") { // milli (CPU); check after binary suffixes
		return parseNum(strings.TrimSuffix(s, "m"), 0.001)
	}
	for suf, mul := range decimal {
		if strings.HasSuffix(s, suf) {
			return parseNum(strings.TrimSuffix(s, suf), mul)
		}
	}
	return parseNum(s, 1)
}

func parseNum(s string, mul float64) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("not a quantity: %q", s)
	}
	return n * mul, nil
}
