package nodeploy

import (
	"fmt"
	"strings"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
)

func init() {
	framework.Register(framework.Test{
		ID:           "scc_restricted_v2_compatibility",
		Name:         "Workload is compatible with restricted-v2 SCC",
		Description:  "When the target SCC is restricted-v2 (the OpenShift default for unprivileged workloads), the pod spec must not request privileged execution, host namespaces, host paths, disallowed volume types, or capabilities outside the SCC's allow-list.",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          sccRestrictedV2Compatibility,
	})

	framework.Register(framework.Test{
		ID:           "scc_no_host_namespace_use",
		Name:         "No workload uses host namespaces unless allowed",
		Description:  "Host network/PID/IPC are only available under the host-* SCCs; setting them on a workload that's expected to run under restricted-v2 will be rejected at admission.",
		Category:     framework.CategoryNoDeploy,
		Environments: openShiftEnv,
		Run:          sccNoHostNamespaceUse,
	})
}

// restricted-v2's volume allow-list. Anything outside this set must be
// declared in app_params.allowed_volumes (e.g. workloads that legitimately
// need an emptyDir.medium=Memory).
var restrictedV2Volumes = map[string]bool{
	"configMap":             true,
	"downwardAPI":           true,
	"emptyDir":              true,
	"persistentVolumeClaim": true,
	"projected":             true,
	"secret":                true,
	"ephemeral":             true,
	"csi":                   true,
}

// sccRestrictedV2Compatibility is an opt-in check. Suites declare which
// pods are expected to run under restricted-v2 via app_params; absent
// configuration means we don't enforce anything (because we can't
// reliably infer SCC binding from a chart alone — that's a cluster-side
// concern).
func sccRestrictedV2Compatibility(ctx *framework.Context) error {
	enforce := boolParam(ctx.AppParams, "scc_restricted_v2_compatibility", "enforce", false)
	if !enforce {
		return nil
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	allowedExtraVolumes := stringSliceParam(ctx.AppParams,
		"scc_restricted_v2_compatibility", "allowed_volumes", nil)
	allowedSet := map[string]bool{}
	for _, v := range allowedExtraVolumes {
		allowedSet[v] = true
	}

	var violations []string
	for _, p := range pods {
		// Pod-level prohibitions.
		if p.PodSpec.HostNetwork {
			violations = append(violations, fmt.Sprintf("%s/%s: hostNetwork=true", p.Kind, p.Name))
		}
		if p.PodSpec.HostPID {
			violations = append(violations, fmt.Sprintf("%s/%s: hostPID=true", p.Kind, p.Name))
		}
		if p.PodSpec.HostIPC {
			violations = append(violations, fmt.Sprintf("%s/%s: hostIPC=true", p.Kind, p.Name))
		}
		for _, v := range p.PodSpec.Volumes {
			kind := volumeKind(v)
			if !restrictedV2Volumes[kind] && !allowedSet[kind] {
				violations = append(violations, fmt.Sprintf(
					"%s/%s: volume %s of kind %s not allowed by restricted-v2",
					p.Kind, p.Name, v.Name, kind))
			}
		}
		// Container-level prohibitions.
		for _, c := range p.PodSpec.Containers {
			if c.SecurityContext != nil {
				if c.SecurityContext.Privileged != nil && *c.SecurityContext.Privileged {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: privileged=true", p.Kind, p.Name, c.Name))
				}
				if c.SecurityContext.AllowPrivilegeEscalation != nil && *c.SecurityContext.AllowPrivilegeEscalation {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: allowPrivilegeEscalation=true",
						p.Kind, p.Name, c.Name))
				}
				if c.SecurityContext.Capabilities != nil {
					for _, cap := range c.SecurityContext.Capabilities.Add {
						violations = append(violations, fmt.Sprintf(
							"%s/%s container %s: requests capability %s (restricted-v2 forbids capability add)",
							p.Kind, p.Name, c.Name, cap))
					}
				}
			}
			// Restricted-v2 requires a non-root effective user.
			runAsUser := effectiveRunAsUser(p.PodSpec.SecurityContext, c.SecurityContext)
			runAsNonRoot := effectiveRunAsNonRoot(p.PodSpec.SecurityContext, c.SecurityContext)
			if runAsUser != nil && *runAsUser == 0 {
				violations = append(violations, fmt.Sprintf(
					"%s/%s container %s: runAsUser=0 (restricted-v2 forbids root)",
					p.Kind, p.Name, c.Name))
			}
			if runAsUser == nil && (runAsNonRoot == nil || !*runAsNonRoot) {
				// restricted-v2 will allocate a UID but won't tolerate
				// runAsNonRoot being explicitly false.
				if runAsNonRoot != nil && !*runAsNonRoot {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: runAsNonRoot=false",
						p.Kind, p.Name, c.Name))
				}
			}
		}
	}
	return joinViolations(violations)
}

func sccNoHostNamespaceUse(ctx *framework.Context) error {
	// Same shape as restricted-v2 check but always-on and only flagging
	// the three host-namespace fields. Useful for suites that don't
	// want to opt into the full restricted-v2 check yet.
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		if p.PodSpec.HostNetwork {
			violations = append(violations, fmt.Sprintf("%s/%s: hostNetwork=true", p.Kind, p.Name))
		}
		if p.PodSpec.HostPID {
			violations = append(violations, fmt.Sprintf("%s/%s: hostPID=true", p.Kind, p.Name))
		}
		if p.PodSpec.HostIPC {
			violations = append(violations, fmt.Sprintf("%s/%s: hostIPC=true", p.Kind, p.Name))
		}
	}
	return joinViolations(violations)
}

func volumeKind(v corev1.Volume) string {
	switch {
	case v.ConfigMap != nil:
		return "configMap"
	case v.Secret != nil:
		return "secret"
	case v.EmptyDir != nil:
		return "emptyDir"
	case v.PersistentVolumeClaim != nil:
		return "persistentVolumeClaim"
	case v.DownwardAPI != nil:
		return "downwardAPI"
	case v.Projected != nil:
		return "projected"
	case v.Ephemeral != nil:
		return "ephemeral"
	case v.CSI != nil:
		return "csi"
	case v.HostPath != nil:
		return "hostPath"
	case v.NFS != nil:
		return "nfs"
	case v.GCEPersistentDisk != nil:
		return "gcePersistentDisk"
	case v.AWSElasticBlockStore != nil:
		return "awsElasticBlockStore"
	}
	return "unknown"
}

// effective* helpers mirror the ones in common/nodeploy/security.go.
// Duplicated here so the openshift package doesn't import a peer test
// package (which would entangle their init() orders).
func effectiveRunAsUser(podSC *corev1.PodSecurityContext, cSC *corev1.SecurityContext) *int64 {
	if cSC != nil && cSC.RunAsUser != nil {
		return cSC.RunAsUser
	}
	if podSC != nil && podSC.RunAsUser != nil {
		return podSC.RunAsUser
	}
	return nil
}

func effectiveRunAsNonRoot(podSC *corev1.PodSecurityContext, cSC *corev1.SecurityContext) *bool {
	if cSC != nil && cSC.RunAsNonRoot != nil {
		return cSC.RunAsNonRoot
	}
	if podSC != nil && podSC.RunAsNonRoot != nil {
		return podSC.RunAsNonRoot
	}
	return nil
}

var _ = strings.Join // keep import alive if helpers above stop using strings
