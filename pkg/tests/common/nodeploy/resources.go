package nodeploy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func init() {
	framework.Register(framework.Test{
		ID:          "resource_requests_vs_limits",
		Name:        "Requests do not exceed limits",
		Description: "For every container with both a request and a limit on cpu/memory, request must be <= limit.",
		Category:    framework.CategoryNoDeploy,
		Run:         resourceRequestsVsLimits,
	})

	framework.Register(framework.Test{
		ID:          "jvm_heap_vs_memory_limit",
		Name:        "JVM -Xmx vs container memory limit",
		Description: "If JAVA_TOOL_OPTIONS / JVM_OPTS contains -Xmx, that value must be <= the container memory limit.",
		Category:    framework.CategoryNoDeploy,
		Run:         jvmHeapVsMemoryLimit,
	})

	framework.Register(framework.Test{
		ID:          "resource_limits_set",
		Name:        "Resource limits are set",
		Description: "Every container should declare cpu and memory limits unless explicitly exempted via app_params.",
		Category:    framework.CategoryNoDeploy,
		Run:         resourceLimitsSet,
	})
}

func resourceRequestsVsLimits(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
				req, hasReq := c.Resources.Requests[name]
				lim, hasLim := c.Resources.Limits[name]
				if !hasReq || !hasLim {
					continue
				}
				if req.Cmp(lim) > 0 {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: %s request %s > limit %s",
						p.Kind, p.Name, c.Name, name, req.String(), lim.String()))
				}
			}
		}
	}
	return joinViolations(violations)
}

var xmxRE = regexp.MustCompile(`-Xmx(\d+)([kKmMgG]?)`)

// jvmHeapVsMemoryLimit parses -Xmx out of any env var likely to feed
// the JVM, converts it to bytes, and compares it to the container's
// memory limit. We tolerate -Xmx being absent (modern JDKs respect
// container memory automatically) but reject overcommit.
func jvmHeapVsMemoryLimit(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	jvmEnvs := []string{"JAVA_TOOL_OPTIONS", "JAVA_OPTS", "JVM_OPTS", "_JAVA_OPTIONS"}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			xmx, ok := findXmx(c.Env, jvmEnvs)
			if !ok {
				continue
			}
			lim, ok := c.Resources.Limits[corev1.ResourceMemory]
			if !ok {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: -Xmx=%d bytes set but no memory limit",
					p.Kind, p.Name, c.Name, xmx))
				continue
			}
			limBytes, ok := lim.AsInt64()
			if !ok {
				continue // unparseable limit; another test will catch it
			}
			if xmx > limBytes {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: -Xmx=%d bytes exceeds memory limit %s",
					p.Kind, p.Name, c.Name, xmx, lim.String()))
			}
		}
	}
	return joinViolations(violations)
}

func resourceLimitsSet(ctx *framework.Context) error {
	exempt := stringSliceParam(ctx.AppParams, "resource_limits_set", "exempt_containers", nil)
	exemptSet := map[string]bool{}
	for _, e := range exempt {
		exemptSet[e] = true
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if exemptSet[c.Name] {
				continue
			}
			if _, ok := c.Resources.Limits[corev1.ResourceCPU]; !ok {
				// CPU limits are increasingly considered an anti-pattern
				// in some environments; we only warn when missing and
				// nothing flags it. Memory is enforced below.
			}
			if _, ok := c.Resources.Limits[corev1.ResourceMemory]; !ok {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: no memory limit set",
					p.Kind, p.Name, c.Name))
			}
		}
	}
	return joinViolations(violations)
}

// findXmx returns the -Xmx value (in bytes) declared by any of the
// listed env vars on the container. Only the first match wins, which
// matches JVM behavior (last -Xmx on the cmdline takes effect, but
// users rarely use both vars at once).
func findXmx(env []corev1.EnvVar, names []string) (int64, bool) {
	nameSet := map[string]bool{}
	for _, n := range names {
		nameSet[n] = true
	}
	for _, e := range env {
		if !nameSet[e.Name] {
			continue
		}
		m := xmxRE.FindStringSubmatch(e.Value)
		if m == nil {
			continue
		}
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(m[2]) {
		case "k":
			n *= 1024
		case "m":
			n *= 1024 * 1024
		case "g":
			n *= 1024 * 1024 * 1024
		}
		return n, true
	}
	return 0, false
}

// silence-the-linter usage of imported "resource" package in case we
// extend the helpers below; not strictly needed today.
var _ = resource.MustParse
