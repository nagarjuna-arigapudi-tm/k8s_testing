// Package nodeploy holds OpenShift-specific no-deploy tests. They
// register themselves with Environments == ["openshift"] so the runner
// only schedules them when the suite's environment is "openshift".
//
// Routes (route.openshift.io/v1) are the OpenShift equivalent of
// Kubernetes Ingress; these checks mirror the ingress consistency
// tests in pkg/tests/common/nodeploy and add a few Route-specific
// assertions around TLS and host uniqueness.
package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	ostypes "github.com/k8s-testing/ktest/pkg/openshift/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

var openShiftEnv = []string{framework.EnvOpenShift}

// validTerminations is the closed set OpenShift accepts.
var validTerminations = map[string]bool{
	"edge":        true,
	"passthrough": true,
	"reencrypt":   true,
}

// validInsecurePolicies is the closed set for insecureEdgeTerminationPolicy.
var validInsecurePolicies = map[string]bool{
	"":         true, // unset is allowed
	"None":     true,
	"Allow":    true,
	"Redirect": true,
}

func init() {
	framework.Register(framework.Test{
		ID:           "route_backend_service_exists",
		Name:         "Route backend Service exists in chart",
		Description:  "Every Route.spec.to.name (and alternateBackends) must reference a Service produced by the chart or marked external.",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          routeBackendServiceExists,
	})

	framework.Register(framework.Test{
		ID:           "route_backend_port_consistency",
		Name:         "Route targetPort matches Service port",
		Description:  "Route.spec.port.targetPort (named or numeric) must exist on the referenced Service's port list.",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		DependsOn:    []string{"route_backend_service_exists"},
		Run:          routeBackendPortConsistency,
	})

	framework.Register(framework.Test{
		ID:           "route_tls_termination_valid",
		Name:         "Route TLS termination is well-formed",
		Description:  "When tls is set, termination must be one of edge/passthrough/reencrypt; insecureEdgeTerminationPolicy must be one of the allowed values; passthrough must not declare a key/cert (they would be ignored).",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          routeTLSTerminationValid,
	})

	framework.Register(framework.Test{
		ID:           "route_host_uniqueness",
		Name:         "No two Routes share the same host+path",
		Description:  "Within a single suite render, two Routes claiming the same (host, path) tuple will conflict at admission time on OpenShift.",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          routeHostUniqueness,
	})

	framework.Register(framework.Test{
		ID:           "route_https_enforcement",
		Name:         "Routes enforce HTTPS when required",
		Description:  "When app_params.require_https is true, every Route must either declare TLS or set insecureEdgeTerminationPolicy=Redirect.",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          routeHTTPSEnforcement,
	})

	framework.Register(framework.Test{
		ID:           "route_wildcard_policy_allowed",
		Name:         "Route wildcardPolicy is on the allow-list",
		Description:  "Wildcard Routes can shadow other apps' hosts; clusters typically disable them. Allow only values in app_params.allowed_wildcard_policies (default: None).",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          routeWildcardPolicyAllowed,
	})
}

// routeBackendServiceExists validates every backend reference (primary
// `to` and `alternateBackends`) against the Services in the chart. The
// kind defaults to Service on OpenShift; we honor that.
func routeBackendServiceExists(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	services := map[string]bool{}
	for _, o := range objs {
		if s, ok := o.(*corev1.Service); ok {
			services[s.Name] = true
		}
	}
	for _, ext := range stringSliceParam(ctx.AppParams, "route_backend_service_exists", "external_services", nil) {
		services[ext] = true
	}

	var violations []string
	for _, o := range objs {
		r, ok := o.(*ostypes.Route)
		if !ok {
			continue
		}
		check := func(label string, ref ostypes.RouteTargetReference) {
			// OpenShift defaults kind to Service when omitted.
			kind := ref.Kind
			if kind == "" {
				kind = "Service"
			}
			if kind != "Service" {
				// Routes can theoretically target other kinds but in
				// practice always target Services; flag the unusual.
				violations = append(violations, fmt.Sprintf(
					"Route %s: %s targets unsupported kind %s", r.Name, label, kind))
				return
			}
			if !services[ref.Name] {
				violations = append(violations, fmt.Sprintf(
					"Route %s: %s Service %q not found in chart (add to external_services if pre-existing)",
					r.Name, label, ref.Name))
			}
		}
		check("backend", r.Spec.To)
		for i, alt := range r.Spec.AlternateBackends {
			check(fmt.Sprintf("alternateBackends[%d]", i), alt)
		}
	}
	return joinViolations(violations)
}

func routeBackendPortConsistency(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	services := map[string]*corev1.Service{}
	for _, o := range objs {
		if s, ok := o.(*corev1.Service); ok {
			services[s.Name] = s
		}
	}
	var violations []string
	for _, o := range objs {
		r, ok := o.(*ostypes.Route)
		if !ok {
			continue
		}
		// A Route with no port is allowed: it implicitly picks the
		// service's single port. We only fail when port is set but the
		// service doesn't expose it.
		if r.Spec.Port == nil {
			continue
		}
		svc, ok := services[r.Spec.To.Name]
		if !ok {
			// route_backend_service_exists already flags this case.
			continue
		}
		if !serviceHasTargetPort(svc, r.Spec.Port.TargetPort) {
			violations = append(violations, fmt.Sprintf(
				"Route %s: targetPort %s not found on Service %s",
				r.Name, r.Spec.Port.TargetPort.String(), svc.Name))
		}
	}
	return joinViolations(violations)
}

func routeTLSTerminationValid(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	var violations []string
	for _, o := range objs {
		r, ok := o.(*ostypes.Route)
		if !ok {
			continue
		}
		tls := r.Spec.TLS
		if tls == nil {
			continue
		}
		if !validTerminations[tls.Termination] {
			violations = append(violations, fmt.Sprintf(
				"Route %s: tls.termination=%q (must be edge|passthrough|reencrypt)",
				r.Name, tls.Termination))
		}
		if !validInsecurePolicies[tls.InsecureEdgeTerminationPolicy] {
			violations = append(violations, fmt.Sprintf(
				"Route %s: invalid insecureEdgeTerminationPolicy=%q (must be None|Allow|Redirect)",
				r.Name, tls.InsecureEdgeTerminationPolicy))
		}
		// Passthrough routes can't terminate TLS at the router, so
		// shipping a cert/key on them is a misconfiguration (it will
		// be silently ignored, which is worse than failing loudly).
		if tls.Termination == "passthrough" {
			if tls.Certificate != "" || tls.Key != "" || tls.CACertificate != "" {
				violations = append(violations, fmt.Sprintf(
					"Route %s: passthrough route ships inline certificate/key, which will be ignored",
					r.Name))
			}
		}
		// Reencrypt expects a destinationCACertificate (so the router
		// can verify the backend's cert). Missing it usually means TLS
		// verification is implicitly skipped — a real failure mode.
		if tls.Termination == "reencrypt" && tls.DestinationCACertificate == "" {
			violations = append(violations, fmt.Sprintf(
				"Route %s: reencrypt route has no destinationCACertificate; router will not verify the backend",
				r.Name))
		}
	}
	return joinViolations(violations)
}

func routeHostUniqueness(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	type loc struct{ namespace, name string }
	seen := map[string]loc{} // "host|path" -> first owner
	var violations []string
	for _, o := range objs {
		r, ok := o.(*ostypes.Route)
		if !ok {
			continue
		}
		if r.Spec.Host == "" {
			// OpenShift will allocate a host; collisions on auto-allocated
			// hosts can't happen within one render.
			continue
		}
		key := r.Spec.Host + "|" + r.Spec.Path
		if prev, ok := seen[key]; ok {
			violations = append(violations, fmt.Sprintf(
				"Route %s/%s collides with %s/%s on host=%s path=%q",
				r.Namespace, r.Name, prev.namespace, prev.name, r.Spec.Host, r.Spec.Path))
			continue
		}
		seen[key] = loc{namespace: r.Namespace, name: r.Name}
	}
	return joinViolations(violations)
}

func routeHTTPSEnforcement(ctx *framework.Context) error {
	required := boolParam(ctx.AppParams, "route_https_enforcement", "require_https", false)
	if !required {
		return nil // opt-in
	}
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	var violations []string
	for _, o := range objs {
		r, ok := o.(*ostypes.Route)
		if !ok {
			continue
		}
		if r.Spec.TLS != nil && r.Spec.TLS.Termination != "" {
			// TLS configured — for edge routes, also require
			// insecureEdgeTerminationPolicy != Allow so plain HTTP
			// can't bypass the TLS terminator.
			if r.Spec.TLS.Termination == "edge" && r.Spec.TLS.InsecureEdgeTerminationPolicy == "Allow" {
				violations = append(violations, fmt.Sprintf(
					"Route %s: TLS edge with insecureEdgeTerminationPolicy=Allow defeats HTTPS enforcement",
					r.Name))
			}
			continue
		}
		// No TLS at all on a route — not HTTPS.
		violations = append(violations, fmt.Sprintf(
			"Route %s: require_https=true but route has no TLS configured", r.Name))
	}
	return joinViolations(violations)
}

func routeWildcardPolicyAllowed(ctx *framework.Context) error {
	allowed := stringSliceParam(ctx.AppParams, "route_wildcard_policy_allowed", "allowed_wildcard_policies",
		[]string{"None", ""}) // "" is treated as None by OpenShift
	allowedSet := map[string]bool{}
	for _, a := range allowed {
		allowedSet[a] = true
	}
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	var violations []string
	for _, o := range objs {
		r, ok := o.(*ostypes.Route)
		if !ok {
			continue
		}
		if !allowedSet[r.Spec.WildcardPolicy] {
			violations = append(violations, fmt.Sprintf(
				"Route %s: wildcardPolicy=%q not in allow-list %v",
				r.Name, r.Spec.WildcardPolicy, allowed))
		}
	}
	return joinViolations(violations)
}

// --- helpers --------------------------------------------------------

func serviceHasTargetPort(svc *corev1.Service, target intstr.IntOrString) bool {
	for _, sp := range svc.Spec.Ports {
		if target.Type == intstr.String {
			if sp.Name == target.StrVal {
				return true
			}
		} else {
			if sp.Port == target.IntVal {
				return true
			}
			// Some charts express the route target as the container
			// port, not the service port. Honor that too.
			if sp.TargetPort.Type == intstr.Int && sp.TargetPort.IntVal == target.IntVal {
				return true
			}
		}
	}
	return false
}

func joinViolations(v []string) error {
	if len(v) == 0 {
		return nil
	}
	return fmt.Errorf("%d violation(s):\n  - %s",
		len(v), strings.Join(v, "\n  - "))
}

func boolParam(params map[string]interface{}, _, key string, def bool) bool {
	if v, ok := params[key].(bool); ok {
		return v
	}
	return def
}

func stringSliceParam(params map[string]interface{}, _, key string, def []string) []string {
	raw, ok := params[key].([]interface{})
	if !ok {
		return def
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		if s, ok := r.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
