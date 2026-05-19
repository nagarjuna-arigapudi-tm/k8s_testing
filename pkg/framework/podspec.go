package framework

import (
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ExtractPodSpecs returns one NamedPodSpec per workload-bearing object in
// the slice. It is in the framework package (rather than pkg/manifest)
// because every test category needs it and we want to avoid an import
// cycle between context.go and manifest helpers.
func ExtractPodSpecs(objs []runtime.Object) []NamedPodSpec {
	var out []NamedPodSpec
	for _, obj := range objs {
		switch o := obj.(type) {
		case *appsv1.Deployment:
			out = append(out, NamedPodSpec{Kind: "Deployment", Name: o.Name, PodSpec: &o.Spec.Template.Spec})
		case *appsv1.StatefulSet:
			out = append(out, NamedPodSpec{Kind: "StatefulSet", Name: o.Name, PodSpec: &o.Spec.Template.Spec})
		case *appsv1.DaemonSet:
			out = append(out, NamedPodSpec{Kind: "DaemonSet", Name: o.Name, PodSpec: &o.Spec.Template.Spec})
		case *appsv1.ReplicaSet:
			out = append(out, NamedPodSpec{Kind: "ReplicaSet", Name: o.Name, PodSpec: &o.Spec.Template.Spec})
		case *batchv1.Job:
			out = append(out, NamedPodSpec{Kind: "Job", Name: o.Name, PodSpec: &o.Spec.Template.Spec})
		case *batchv1.CronJob:
			out = append(out, NamedPodSpec{Kind: "CronJob", Name: o.Name, PodSpec: &o.Spec.JobTemplate.Spec.Template.Spec})
		case *corev1.Pod:
			out = append(out, NamedPodSpec{Kind: "Pod", Name: o.Name, PodSpec: &o.Spec})
		}
	}
	return out
}
