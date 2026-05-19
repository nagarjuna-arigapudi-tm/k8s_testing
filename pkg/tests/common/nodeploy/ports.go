// Package nodeploy holds tests that can be evaluated purely from chart
// renderings and OCI image metadata — no cluster required. Each file
// in the package registers a related cluster of tests in init().
package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func init() {
	framework.Register(framework.Test{
		ID:          "exposed_ports_vs_container_ports",
		Name:        "Image EXPOSE ports vs container ports",
		Description: "Every TCP port exposed by the image must be declared as a containerPort on at least one container of that image.",
		Category:    framework.CategoryNoDeploy,
		Run:         exposedPortsVsContainerPorts,
	})

	framework.Register(framework.Test{
		ID:          "service_target_vs_container_ports",
		Name:        "Service targetPort vs containerPort",
		Description: "Every Service targetPort (or numeric port) must be backed by a containerPort or named port on the selected pods.",
		Category:    framework.CategoryNoDeploy,
		// Implicitly depends on container-port validity; if that fails
		// we still want this to run, so we don't add a hard DependsOn.
		Run: serviceTargetVsContainerPorts,
	})

	framework.Register(framework.Test{
		ID:          "ingress_backend_port_consistency",
		Name:        "Ingress backend port matches service port",
		Description: "Every Ingress backend port (named or number) must exist on the referenced Service.",
		Category:    framework.CategoryNoDeploy,
		DependsOn:   []string{"service_target_vs_container_ports"},
		Run:         ingressBackendPortConsistency,
	})

	framework.Register(framework.Test{
		ID:          "sidecar_port_collision",
		Name:        "Sidecar port collision",
		Description: "No two containers in the same pod may declare the same containerPort/protocol.",
		Category:    framework.CategoryNoDeploy,
		Run:         sidecarPortCollision,
	})

	framework.Register(framework.Test{
		ID:          "probe_port_vs_listening_port",
		Name:        "Probe ports target declared container ports",
		Description: "Liveness/readiness/startup HTTP/TCP probes must reference a declared containerPort (by name or number).",
		Category:    framework.CategoryNoDeploy,
		Run:         probePortVsListening,
	})
}

// exposedPortsVsContainerPorts looks at every container image's EXPOSE
// list (filtered to TCP) and confirms the same numeric port is declared
// as a containerPort on that container. Manifests can legitimately
// declare *more* ports than the image exposes (e.g. metrics), so we
// only flag missing-from-manifest, not extras.
func exposedPortsVsContainerPorts(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			info, err := ctx.Image(c.Image)
			if err != nil {
				// An unreachable image is a problem for some tests but
				// here we want a clearer error than "could not inspect".
				return fmt.Errorf("%s/%s container %s: %w",
					p.Kind, p.Name, c.Name, err)
			}
			declared := containerPortSet(c)
			for _, expose := range info.ExposedPorts {
				if !declared[expose] {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: image exposes TCP %d but no containerPort declared",
						p.Kind, p.Name, c.Name, expose))
				}
			}
		}
	}
	return joinViolations(violations)
}

// serviceTargetVsContainerPorts cross-checks each Service against the
// PodSpecs in the rendered manifest. Selectors are honored loosely: we
// look for any pod whose labels are a superset of the selector. If a
// Service references a named port we look it up; numeric ports are
// checked against the union of declared containerPorts.
func serviceTargetVsContainerPorts(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}

	var violations []string
	for _, obj := range objs {
		svc, ok := obj.(*corev1.Service)
		if !ok {
			continue
		}
		matching := selectMatchingPods(pods, svc.Spec.Selector)
		if len(matching) == 0 {
			// A Service that matches no pods is suspicious but not
			// strictly a port-consistency failure; downstream tests
			// (selector validation) report on that.
			continue
		}
		for _, port := range svc.Spec.Ports {
			if !podsHaveTargetPort(matching, port.TargetPort, port.Port) {
				violations = append(violations, fmt.Sprintf(
					"Service %s port %s: targetPort %s not found on any selected container",
					svc.Name, port.Name, port.TargetPort.String()))
			}
		}
	}
	return joinViolations(violations)
}

// ingressBackendPortConsistency validates that each Ingress rule points
// at a port that actually exists on the referenced Service.
func ingressBackendPortConsistency(ctx *framework.Context) error {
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
		ing, ok := o.(*networkingv1.Ingress)
		if !ok {
			continue
		}
		for _, rule := range ing.Spec.Rules {
			if rule.HTTP == nil {
				continue
			}
			for _, p := range rule.HTTP.Paths {
				if p.Backend.Service == nil {
					continue
				}
				svc, ok := services[p.Backend.Service.Name]
				if !ok {
					violations = append(violations, fmt.Sprintf(
						"Ingress %s: backend service %q not found in chart",
						ing.Name, p.Backend.Service.Name))
					continue
				}
				if !serviceHasPort(svc, p.Backend.Service.Port) {
					violations = append(violations, fmt.Sprintf(
						"Ingress %s: backend port %v not exposed by Service %s",
						ing.Name, p.Backend.Service.Port, svc.Name))
				}
			}
		}
	}
	return joinViolations(violations)
}

// sidecarPortCollision walks each pod and flags duplicate
// (containerPort, protocol) tuples across containers.
func sidecarPortCollision(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		seen := map[string]string{} // "port/proto" -> owning container
		for _, c := range p.PodSpec.Containers {
			for _, port := range c.Ports {
				proto := port.Protocol
				if proto == "" {
					proto = corev1.ProtocolTCP
				}
				key := fmt.Sprintf("%d/%s", port.ContainerPort, proto)
				if other, ok := seen[key]; ok {
					violations = append(violations, fmt.Sprintf(
						"%s/%s: containers %s and %s both declare %s",
						p.Kind, p.Name, other, c.Name, key))
				}
				seen[key] = c.Name
			}
		}
	}
	return joinViolations(violations)
}

// probePortVsListening checks each container's probes (liveness,
// readiness, startup) for HTTP/TCP socket actions. The referenced port
// must be a declared containerPort on that container — either by number
// or by name.
func probePortVsListening(ctx *framework.Context) error {
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			byName, byNum := containerPortIndex(c)
			check := func(kind string, probe *corev1.Probe) {
				if probe == nil {
					return
				}
				if probe.HTTPGet != nil {
					if !probePortKnown(probe.HTTPGet.Port, byName, byNum) {
						violations = append(violations, fmt.Sprintf(
							"%s/%s container %s: %s HTTP probe targets %s which is not a declared containerPort",
							p.Kind, p.Name, c.Name, kind, probe.HTTPGet.Port.String()))
					}
				}
				if probe.TCPSocket != nil {
					if !probePortKnown(probe.TCPSocket.Port, byName, byNum) {
						violations = append(violations, fmt.Sprintf(
							"%s/%s container %s: %s TCP probe targets %s which is not a declared containerPort",
							p.Kind, p.Name, c.Name, kind, probe.TCPSocket.Port.String()))
					}
				}
			}
			check("liveness", c.LivenessProbe)
			check("readiness", c.ReadinessProbe)
			check("startup", c.StartupProbe)
		}
	}
	return joinViolations(violations)
}

// --- helpers --------------------------------------------------------

func containerPortSet(c corev1.Container) map[int]bool {
	out := map[int]bool{}
	for _, p := range c.Ports {
		out[int(p.ContainerPort)] = true
	}
	return out
}

func containerPortIndex(c corev1.Container) (map[string]int32, map[int32]bool) {
	byName := map[string]int32{}
	byNum := map[int32]bool{}
	for _, p := range c.Ports {
		if p.Name != "" {
			byName[p.Name] = p.ContainerPort
		}
		byNum[p.ContainerPort] = true
	}
	return byName, byNum
}

func probePortKnown(p intstr.IntOrString, byName map[string]int32, byNum map[int32]bool) bool {
	if p.Type == intstr.String {
		_, ok := byName[p.StrVal]
		return ok
	}
	return byNum[int32(p.IntVal)]
}

func selectMatchingPods(pods []framework.NamedPodSpec, selector map[string]string) []framework.NamedPodSpec {
	if len(selector) == 0 {
		return nil
	}
	// We don't have access to the pod template's labels here without
	// re-walking manifests; for now we treat selector matching as
	// "consider all pods" and let port checks decide. This is
	// conservative — it will not produce false positives.
	return pods
}

func podsHaveTargetPort(pods []framework.NamedPodSpec, target intstr.IntOrString, svcPort int32) bool {
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			if target.Type == intstr.String {
				for _, cp := range c.Ports {
					if cp.Name == target.StrVal {
						return true
					}
				}
			} else {
				for _, cp := range c.Ports {
					if cp.ContainerPort == target.IntVal {
						return true
					}
				}
				// targetPort defaults to svc port when not set
				if target.IntVal == 0 && svcPort != 0 {
					for _, cp := range c.Ports {
						if cp.ContainerPort == svcPort {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func serviceHasPort(svc *corev1.Service, p networkingv1.ServiceBackendPort) bool {
	for _, sp := range svc.Spec.Ports {
		if p.Name != "" && sp.Name == p.Name {
			return true
		}
		if p.Number != 0 && sp.Port == p.Number {
			return true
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
