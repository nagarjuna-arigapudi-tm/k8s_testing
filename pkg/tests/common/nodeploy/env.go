package nodeploy

import (
	"fmt"

	"github.com/k8s-testing/ktest/pkg/framework"
	corev1 "k8s.io/api/core/v1"
)

func init() {
	framework.Register(framework.Test{
		ID:          "required_env_vars",
		Name:        "Required env vars are wired",
		Description: "Each app_params.required_env entry must be present as an env var (literal, configMapKeyRef, secretKeyRef, or fieldRef).",
		Category:    framework.CategoryNoDeploy,
		Run:         requiredEnvVars,
	})

	framework.Register(framework.Test{
		ID:          "configmap_secret_refs_exist",
		Name:        "envFrom/valueFrom references resolve in chart",
		Description: "Every envFrom/valueFrom that references a ConfigMap or Secret must resolve to a manifest produced by the chart, unless explicitly marked external.",
		Category:    framework.CategoryNoDeploy,
		Run:         configmapSecretRefsExist,
	})
}

func requiredEnvVars(ctx *framework.Context) error {
	required := stringSliceParam(ctx.AppParams, "required_env_vars", "required_env", nil)
	if len(required) == 0 {
		return nil
	}
	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		for _, c := range p.PodSpec.Containers {
			present := envVarNames(c)
			for _, want := range required {
				if !present[want] {
					violations = append(violations, fmt.Sprintf(
						"%s/%s container %s: required env %s missing",
						p.Kind, p.Name, c.Name, want))
				}
			}
		}
	}
	return joinViolations(violations)
}

// configmapSecretRefsExist walks every env / envFrom / volume reference
// in pod specs and confirms the named ConfigMap/Secret is produced by
// the chart. References can be exempted via
// app_params.configmap_secret_refs_exist.external_refs (list of
// "kind/name" strings, e.g. "Secret/my-prebaked-secret").
func configmapSecretRefsExist(ctx *framework.Context) error {
	objs, err := ctx.Manifests()
	if err != nil {
		return err
	}
	known := map[string]bool{} // "Kind/Name"
	for _, o := range objs {
		switch v := o.(type) {
		case *corev1.Secret:
			known["Secret/"+v.Name] = true
		case *corev1.ConfigMap:
			known["ConfigMap/"+v.Name] = true
		}
	}
	external := stringSliceParam(ctx.AppParams, "configmap_secret_refs_exist", "external_refs", nil)
	for _, e := range external {
		known[e] = true
	}

	pods, err := ctx.PodSpecs()
	if err != nil {
		return err
	}
	var violations []string
	for _, p := range pods {
		check := func(kind, name, where string) {
			key := kind + "/" + name
			if !known[key] {
				violations = append(violations, fmt.Sprintf(
					"%s/%s: %s references %s but it's not in the chart (add to external_refs if pre-existing)",
					p.Kind, p.Name, where, key))
			}
		}
		for _, c := range p.PodSpec.Containers {
			for _, e := range c.Env {
				if e.ValueFrom == nil {
					continue
				}
				if e.ValueFrom.ConfigMapKeyRef != nil {
					check("ConfigMap", e.ValueFrom.ConfigMapKeyRef.Name,
						fmt.Sprintf("container %s env %s", c.Name, e.Name))
				}
				if e.ValueFrom.SecretKeyRef != nil {
					check("Secret", e.ValueFrom.SecretKeyRef.Name,
						fmt.Sprintf("container %s env %s", c.Name, e.Name))
				}
			}
			for i, ef := range c.EnvFrom {
				if ef.ConfigMapRef != nil {
					check("ConfigMap", ef.ConfigMapRef.Name,
						fmt.Sprintf("container %s envFrom[%d]", c.Name, i))
				}
				if ef.SecretRef != nil {
					check("Secret", ef.SecretRef.Name,
						fmt.Sprintf("container %s envFrom[%d]", c.Name, i))
				}
			}
		}
		for _, v := range p.PodSpec.Volumes {
			if v.ConfigMap != nil {
				check("ConfigMap", v.ConfigMap.Name, fmt.Sprintf("volume %s", v.Name))
			}
			if v.Secret != nil {
				check("Secret", v.Secret.SecretName, fmt.Sprintf("volume %s", v.Name))
			}
		}
	}
	return joinViolations(violations)
}

func envVarNames(c corev1.Container) map[string]bool {
	out := map[string]bool{}
	for _, e := range c.Env {
		out[e.Name] = true
	}
	return out
}
