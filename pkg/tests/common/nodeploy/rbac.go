package nodeploy

import (
	"fmt"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
)

func init() {
	framework.Register(framework.Test{
		ID:          "serviceaccount_rbac_consistency",
		Name:        "ServiceAccounts referenced by pods exist",
		Description: "Every spec.serviceAccountName referenced by a pod must be produced by the chart or marked as external.",
		Category:    framework.CategoryNoDeploy,
		Run:         serviceAccountRBACConsistency,
	})

	framework.Register(framework.Test{
		ID:          "rolebindings_reference_known_subjects",
		Name:        "RoleBindings/ClusterRoleBindings reference known SAs",
		Description: "Every subject of kind ServiceAccount in a Role/ClusterRoleBinding must exist in the chart or external_service_accounts.",
		Category:    framework.CategoryNoDeploy,
		Run:         roleBindingsReferenceKnownSubjects,
	})
}

func serviceAccountRBACConsistency(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	known := map[string]bool{"default": true}
	for _, o := range objs {
		if sa, ok := o.(*corev1.ServiceAccount); ok {
			known[sa.Name] = true
		}
	}
	for _, e := range stringSliceParam(ctx.AppParams, "serviceaccount_rbac_consistency", "external_service_accounts", nil) {
		known[e] = true
	}

	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		name := p.PodSpec.ServiceAccountName
		if name == "" {
			continue
		}
		if !known[name] {
			violations = append(violations, fmt.Sprintf(
				"%s/%s: references ServiceAccount %q which doesn't exist in the chart",
				p.Kind, p.Name, name))
		}
	}
	return joinViolations(violations)
}

func roleBindingsReferenceKnownSubjects(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, o := range objs {
		if sa, ok := o.(*corev1.ServiceAccount); ok {
			known[sa.Name] = true
		}
	}
	for _, e := range stringSliceParam(ctx.AppParams, "rolebindings_reference_known_subjects", "external_service_accounts", nil) {
		known[e] = true
	}
	check := func(name string, subjects []rbacv1.Subject) []string {
		var v []string
		for _, s := range subjects {
			if s.Kind != "ServiceAccount" {
				continue
			}
			if !known[s.Name] {
				v = append(v, fmt.Sprintf(
					"%s references ServiceAccount %q which doesn't exist in the chart",
					name, s.Name))
			}
		}
		return v
	}
	var violations []string
	for _, o := range objs {
		switch b := o.(type) {
		case *rbacv1.RoleBinding:
			violations = append(violations, check("RoleBinding/"+b.Name, b.Subjects)...)
		case *rbacv1.ClusterRoleBinding:
			violations = append(violations, check("ClusterRoleBinding/"+b.Name, b.Subjects)...)
		}
	}
	return joinViolations(violations)
}
