// Package types defines local Go types for OpenShift CRDs that the
// framework's tests introspect. We declare them here instead of
// depending on github.com/openshift/api to keep the dependency tree
// small — the openshift/api module pulls in roughly a hundred packages
// for types we don't use.
//
// Only the fields actually referenced by tests are declared; the rest
// are intentionally absent so the type stays auditable at a glance.
package types

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/k8s-testing/ktest/pkg/helm"
)

// GroupVersion is route.openshift.io/v1.
var GroupVersion = schema.GroupVersion{Group: "route.openshift.io", Version: "v1"}

// Route is a thin mirror of route.openshift.io/v1 Route. Only the spec
// fields used by no-deploy tests are modelled.
type Route struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              RouteSpec `json:"spec"`
}

// RouteSpec mirrors the upstream RouteSpec for the fields we read.
type RouteSpec struct {
	Host              string                `json:"host,omitempty"`
	Path              string                `json:"path,omitempty"`
	To                RouteTargetReference  `json:"to"`
	AlternateBackends []RouteTargetReference `json:"alternateBackends,omitempty"`
	Port              *RoutePort            `json:"port,omitempty"`
	TLS               *TLSConfig            `json:"tls,omitempty"`
	WildcardPolicy    string                `json:"wildcardPolicy,omitempty"`
}

// RouteTargetReference points at a Service (Kind defaults to "Service"
// when unset, matching OpenShift's behavior).
type RouteTargetReference struct {
	Kind   string `json:"kind,omitempty"`
	Name   string `json:"name"`
	Weight *int32 `json:"weight,omitempty"`
}

// RoutePort selects which service port the route forwards to.
type RoutePort struct {
	TargetPort intstr.IntOrString `json:"targetPort"`
}

// TLSConfig models the route's TLS settings. We don't model the inline
// certificate/key fields — checking *those* is the job of secret
// rotation tooling, not a structural test. We do flag missing
// terminations and unknown insecureEdgeTerminationPolicy values.
type TLSConfig struct {
	Termination                   string `json:"termination"`
	InsecureEdgeTerminationPolicy string `json:"insecureEdgeTerminationPolicy,omitempty"`
	// Presence-only fields:
	Certificate              string `json:"certificate,omitempty"`
	Key                      string `json:"key,omitempty"`
	CACertificate            string `json:"caCertificate,omitempty"`
	DestinationCACertificate string `json:"destinationCACertificate,omitempty"`
	ExternalCertificate      *struct {
		Name string `json:"name"`
	} `json:"externalCertificate,omitempty"`
}

// --- runtime.Object plumbing ---------------------------------------

// DeepCopyObject implements runtime.Object. The framework only reads
// from rendered objects so a shallow copy via the standard library's
// JSON round-trip would also be safe, but a struct copy is cheaper
// and good enough since none of these fields are aliased after decode.
func (r *Route) DeepCopyObject() runtime.Object {
	out := *r
	if r.Spec.AlternateBackends != nil {
		out.Spec.AlternateBackends = append([]RouteTargetReference(nil), r.Spec.AlternateBackends...)
	}
	if r.Spec.Port != nil {
		p := *r.Spec.Port
		out.Spec.Port = &p
	}
	if r.Spec.TLS != nil {
		t := *r.Spec.TLS
		out.Spec.TLS = &t
	}
	if r.Spec.To.Weight != nil {
		w := *r.Spec.To.Weight
		out.Spec.To.Weight = &w
	}
	return &out
}

// RouteList is needed for the scheme to accept Route documents in some
// configurations. We don't currently render lists, but registering the
// list type is free and prevents future surprises.
type RouteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Route `json:"items"`
}

func (l *RouteList) DeepCopyObject() runtime.Object {
	out := *l
	if l.Items != nil {
		out.Items = make([]Route, len(l.Items))
		for i, item := range l.Items {
			out.Items[i] = *item.DeepCopyObject().(*Route)
		}
	}
	return &out
}

// AddToScheme registers Route/RouteList with the supplied scheme. It
// satisfies helm.SchemeAddition.
func AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion,
		&Route{},
		&RouteList{},
	)
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}

// init registers the scheme addition so the helm decoder picks up Routes
// without the caller needing to know about openshift types. cmd/ktest
// blank-imports this package to enable it.
func init() {
	helm.RegisterSchemeAddition(AddToScheme)
}
