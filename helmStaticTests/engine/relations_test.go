package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workload(kind, name string, portNames ...string) Doc {
	var ports []interface{}
	for _, p := range portNames {
		ports = append(ports, map[string]interface{}{"name": p})
	}
	return Doc{Kind: kind, Name: name, Body: map[string]interface{}{
		"kind":     kind,
		"metadata": map[string]interface{}{"name": name},
		"spec": map[string]interface{}{"template": map[string]interface{}{
			"spec": map[string]interface{}{"containers": []interface{}{
				map[string]interface{}{"name": "app", "ports": ports},
			}},
		}},
	}}
}

func svc(name string, targetPorts ...string) Doc {
	var ports []interface{}
	for _, tp := range targetPorts {
		ports = append(ports, map[string]interface{}{"targetPort": tp})
	}
	return Doc{Kind: "Service", Name: name, Body: map[string]interface{}{
		"kind":     "Service",
		"metadata": map[string]interface{}{"name": name},
		"spec":     map[string]interface{}{"ports": ports},
	}}
}

func route(name, to string) Doc {
	return Doc{Kind: "Route", Name: name, Body: map[string]interface{}{
		"kind":     "Route",
		"metadata": map[string]interface{}{"name": name},
		"spec":     map[string]interface{}{"to": map[string]interface{}{"name": to}},
	}}
}

var portsResolve = Relation{
	Name: "ServicePortsResolveToContainerPorts", Condition: CondSubset,
	From: Selector{Kinds: StringList{"Service"}, Path: "$.spec.ports[*].targetPort"},
	To: Selector{Kinds: StringList{"Deployment", "StatefulSet", "DaemonSet"},
		Path: "$.spec.template.spec.containers[*].ports[*].name"},
}

// THE case this mechanism exists for: three Services whose pods are carried by
// DIFFERENT workload kinds. Naming a single kind would gather an incomplete set
// - and an incomplete set still satisfies Subset for the values it does contain,
// so the check would PASS while missing the ones it could not see.
func TestRelationUnionsAcrossWorkloadKinds(t *testing.T) {
	m := Manifests{
		svc("a", "http"), svc("b", "grpc"), svc("c", "metrics"),
		workload("Deployment", "dep", "http"),
		workload("StatefulSet", "sts", "grpc"),
		workload("DaemonSet", "ds", "metrics"),
	}
	if res := RunRelation(portsResolve, m); !res.Passed {
		t.Fatalf("union across kinds should satisfy the relation, got: %s", res.Message)
	}

	// Same chart, but the StatefulSet stops exposing grpc. Service b now points
	// at a port no workload has, and that MUST be caught.
	broken := Manifests{
		svc("a", "http"), svc("b", "grpc"), svc("c", "metrics"),
		workload("Deployment", "dep", "http"),
		workload("StatefulSet", "sts"),
		workload("DaemonSet", "ds", "metrics"),
	}
	res := RunRelation(portsResolve, broken)
	if res.Passed {
		t.Fatal("a Service targetPort with no container port behind it must fail")
	}
	if !strings.Contains(res.Message, "grpc") {
		t.Errorf("the failure must name the offending value, got: %s", res.Message)
	}
}

// No Routes at all does not violate "every Route targets a Service". Reporting
// a pass would claim a check that never ran; reporting a failure would be wrong.
func TestRelationSkipsWhenFromSideIsAbsent(t *testing.T) {
	r := Relation{Name: "EveryRouteTargetsAService", Condition: CondSubset,
		From: Selector{Kinds: StringList{"Route"}, Path: "$.spec.to.name"},
		To:   Selector{Kinds: StringList{"Service"}, Path: "$.metadata.name"}}

	res := RunRelation(r, Manifests{svc("only-a-service")})
	if !res.Skipped {
		t.Errorf("with no Routes the relation should skip, got passed=%v: %s", res.Passed, res.Message)
	}
	if !strings.Contains(res.Message, "no Route manifests rendered") {
		t.Errorf("the skip should say why, got: %s", res.Message)
	}
}

// The vacuous-truth trap: Routes exist and there are NO Services. A plain Subset
// against an empty set would be satisfied. It must fail instead.
func TestRelationFailsWhenToSideIsEmpty(t *testing.T) {
	r := Relation{Name: "EveryRouteTargetsAService", Condition: CondSubset,
		From: Selector{Kinds: StringList{"Route"}, Path: "$.spec.to.name"},
		To:   Selector{Kinds: StringList{"Service"}, Path: "$.metadata.name"}}

	res := RunRelation(r, Manifests{route("r1", "missing-service")})
	if res.Passed || res.Skipped {
		t.Fatalf("routes with no Services at all must fail, got passed=%v skipped=%v", res.Passed, res.Skipped)
	}
	if !strings.Contains(res.Message, "nothing for it to relate to") {
		t.Errorf("the failure should explain the empty other side, got: %s", res.Message)
	}
}

// A Route pointing at a Service that does not exist is the headline case.
func TestRelationNamesTheOffendingRoute(t *testing.T) {
	r := Relation{Name: "EveryRouteTargetsAService", Condition: CondSubset,
		From: Selector{Kinds: StringList{"Route"}, Path: "$.spec.to.name"},
		To:   Selector{Kinds: StringList{"Service"}, Path: "$.metadata.name"}}

	defer EnableAudit(EnableAudit(true))
	m := Manifests{route("good", "svc-a"), route("orphan", "svc-gone"), svc("svc-a")}
	res := RunRelation(r, m)
	if res.Passed {
		t.Fatal("a Route with no Service behind it must fail")
	}
	if !strings.Contains(res.Message, "svc-gone") {
		t.Errorf("failure should name the missing target, got: %s", res.Message)
	}

	// The audit has to show the LIST OF ROUTES, not just the union.
	rec := AuditEntries()[0].String()
	for _, want := range []string{
		"check=relation/EveryRouteTargetsAService",
		"condition=Subset",
		"result=FAIL",
		"Route/good -> [svc-a]",
		"Route/orphan -> [svc-gone]",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("audit entry is missing %q\n  entry: %s", want, rec)
		}
	}
}

// Several paths on one side are unioned, and a manifest contributing through
// more than one path is listed ONCE.
func TestRelationUnionsSeveralPathsPerSide(t *testing.T) {
	defer EnableAudit(EnableAudit(true))
	d := workload("Deployment", "dep", "http")
	c := d.Body["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})["containers"].([]interface{})[0].(map[string]interface{})
	c["livenessProbe"] = map[string]interface{}{"httpGet": map[string]interface{}{"port": "http"}}
	c["readinessProbe"] = map[string]interface{}{"httpGet": map[string]interface{}{"port": "http"}}

	r := Relation{Name: "ProbePortsAreContainerPorts", Condition: CondSubset,
		From: Selector{Kinds: StringList{"Deployment"}, Paths: StringList{
			"$.spec.template.spec.containers[*].livenessProbe.httpGet.port",
			"$.spec.template.spec.containers[*].readinessProbe.httpGet.port",
		}},
		To: Selector{Kinds: StringList{"Deployment"},
			Path: "$.spec.template.spec.containers[*].ports[*].name"}}

	if res := RunRelation(r, Manifests{d}); !res.Passed {
		t.Fatalf("probes pointing at a real container port should pass: %s", res.Message)
	}
	rec := AuditEntries()[0].String()
	if n := strings.Count(rec, "Deployment/dep ->"); n != 2 { // once per side
		t.Errorf("a manifest contributing via two paths should be listed once per side, got %d lines:\n%s", n, rec)
	}
}

func TestValidateRelationsCatchesBadInput(t *testing.T) {
	errs := ValidateRelations([]Relation{
		{Name: "", Condition: CondSubset},
		{Name: "Dup", Condition: "Nonsense",
			From: Selector{Kinds: StringList{"Route"}, Path: "$.x"},
			To:   Selector{Kinds: StringList{"Service"}, Path: "$.y"}},
		{Name: "Dup", Condition: CondSubset,
			From: Selector{Kinds: StringList{"Route"}, Path: "$.x"},
			To:   Selector{Kinds: StringList{"Service"}, Path: "$.y"}},
	})
	joined := ""
	for _, e := range errs {
		joined += e.Error() + "\n"
	}
	for _, want := range []string{"name is required", "unknown condition", "duplicate relation name", "at least one kind"} {
		if !strings.Contains(joined, want) {
			t.Errorf("validation should report %q, got:\n%s", want, joined)
		}
	}
}

// A canary is often a bare ReplicaSet (or a second Deployment, or a Rollout)
// beside the stable workload. Leaving ReplicaSet out of the kind list breaks in
// BOTH directions, which is why the group exists.
func TestKindGroupCoversCanaryReplicaSet(t *testing.T) {
	m := Manifests{
		svc("stable", "http"), svc("canary", "canary-http"),
		workload("Deployment", "stable-dep", "http"),
		workload("ReplicaSet", "canary-rs", "canary-http"),
	}
	rel := []Relation{{
		Name: "ServicePortsResolveToContainerPorts", Condition: CondSubset,
		From: Selector{Kinds: StringList{"Service"}, Path: "$.spec.ports[*].targetPort"},
		To: Selector{Kinds: StringList{"@workloads"},
			Path: "$.spec.template.spec.containers[*].ports[*].name"},
	}}

	// Without the group - the old, hand-listed form - the canary's port lives on
	// a kind nothing looks at, and the relation reports a FALSE FAILURE.
	narrow := rel[0]
	narrow.To.Kinds = StringList{"Deployment", "StatefulSet", "DaemonSet"}
	if res := RunRelation(narrow, m); res.Passed {
		t.Fatal("this case is supposed to fail without ReplicaSet - the test below proves the group fixes it")
	}

	if errs := ExpandKindGroups(rel, nil); len(errs) > 0 {
		t.Fatalf("expanding @workloads: %v", errs)
	}
	if res := RunRelation(rel[0], m); !res.Passed {
		t.Errorf("@workloads must cover a canary ReplicaSet, got: %s", res.Message)
	}
}

// The other direction: a kind missing from `from` is never examined at all, so
// a broken canary probe reports as skipped rather than failing.
func TestKindGroupCoversCanaryOnTheFromSide(t *testing.T) {
	rs := workload("ReplicaSet", "canary", "http")
	c := rs.Body["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})["containers"].([]interface{})[0].(map[string]interface{})
	c["livenessProbe"] = map[string]interface{}{"httpGet": map[string]interface{}{"port": "does-not-exist"}}
	m := Manifests{workload("Deployment", "stable", "http"), rs}

	rel := []Relation{{
		Name: "ProbePortsAreContainerPorts", Condition: CondSubset,
		From: Selector{Kinds: StringList{"@workloads"},
			Path: "$.spec.template.spec.containers[*].livenessProbe.httpGet.port"},
		To: Selector{Kinds: StringList{"@workloads"},
			Path: "$.spec.template.spec.containers[*].ports[*].name"},
	}}
	if errs := ExpandKindGroups(rel, nil); len(errs) > 0 {
		t.Fatalf("expanding: %v", errs)
	}
	res := RunRelation(rel[0], m)
	if res.Passed || res.Skipped {
		t.Errorf("a canary probe pointing at a non-existent port must FAIL, got passed=%v skipped=%v: %s",
			res.Passed, res.Skipped, res.Message)
	}
}

// A typo in a group name must be an error. Expanding it to nothing would
// silently narrow the relation to no kinds at all.
func TestUnknownKindGroupIsAnError(t *testing.T) {
	rel := []Relation{{Name: "R",
		From: Selector{Kinds: StringList{"@wrokloads"}, Path: "$.x"},
		To:   Selector{Kinds: StringList{"Service"}, Path: "$.y"}}}
	errs := ExpandKindGroups(rel, nil)
	if len(errs) == 0 {
		t.Fatal("an unknown kind group must be reported, not expanded to nothing")
	}
	// The message must name the typo AND list what is actually declared, which
	// is how you spot a one-letter slip. The list is not asserted verbatim -
	// adding a group is a routine change and should not fail this test.
	msg := errs[0].Error()
	if !strings.Contains(msg, "wrokloads") || !strings.Contains(msg, "declared:") ||
		!strings.Contains(msg, "workloads)") {
		t.Errorf("the error should name the typo and what is declared, got: %v", errs[0])
	}
}

// Groups and literal kinds mix, and duplicates collapse.
func TestKindGroupMixesWithLiteralKinds(t *testing.T) {
	rel := []Relation{{Name: "R",
		From: Selector{Kinds: StringList{"@workloads", "Deployment", "Route"}, Path: "$.x"},
		To:   Selector{Kinds: StringList{"Service"}, Path: "$.y"}}}
	if errs := ExpandKindGroups(rel, nil); len(errs) > 0 {
		t.Fatalf("expanding: %v", errs)
	}
	got := strings.Join(rel[0].From.Kinds, ",")
	if !strings.Contains(got, "Route") {
		t.Errorf("a literal kind alongside a group must survive: %s", got)
	}
	if strings.Count(got, "Deployment") != 1 {
		t.Errorf("a kind named twice should appear once: %s", got)
	}
}

// A policy file carries BOTH mechanisms: manifest-shaped constraints and, under
// the reserved `relations:` key, cross-over checks. Two files to maintain - a
// corporate standards.yaml and an org-unit guardrails.yaml - not two per
// mechanism.
func TestPolicyFileCarriesConstraintsAndRelations(t *testing.T) {
	p := filepath.Join(t.TempDir(), "guardrails.yaml")
	body := `
Deployment:
  spec:
    replicas: [1-5]

relations:
  - name: PortsAreDeclared
    condition: Subset
    from:
      kinds: [Service]
      path: $.spec.ports[*].targetPort
    to:
      kinds: [Deployment]
      path: $.spec.template.spec.containers[*].ports[*].name
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	pol, err := LoadPolicy(p, "guardrail", map[string]interface{}{}, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(pol.Entries) != 1 {
		t.Errorf("expected 1 constraint entry, got %d", len(pol.Entries))
	}
	if len(pol.Relations) != 1 {
		t.Fatalf("expected 1 relation, got %d", len(pol.Relations))
	}
	// The source labels both, so `only: [guardrail/*]` selects the whole policy.
	if got := RelationName(pol.Relations[0]); got != "guardrail/PortsAreDeclared" {
		t.Errorf("relation name = %q, want guardrail/PortsAreDeclared", got)
	}
	// `relations` must NOT be walked as if it were a manifest kind.
	for _, e := range pol.Entries {
		if e.Kind == RelationsKey {
			t.Errorf("the reserved key was treated as a manifest kind: %+v", e)
		}
	}
}

// The same relation in the two files gets two different names, which is what
// keeps corporate standards and an org unit's guardrails separable.
func TestSameRelationInBothFilesIsNamedBySource(t *testing.T) {
	dir := t.TempDir()
	body := "relations:\n  - name: Shared\n    condition: Subset\n    from: {kinds: [Service], path: $.a}\n    to: {kinds: [Deployment], path: $.b}\n"
	for _, f := range []string{"standards.yaml", "guardrails.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	std, err := LoadPolicy(filepath.Join(dir, "standards.yaml"), "standard", map[string]interface{}{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	gr, err := LoadPolicy(filepath.Join(dir, "guardrails.yaml"), "guardrail", map[string]interface{}{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := RelationName(std.Relations[0]), RelationName(gr.Relations[0]); a == b {
		t.Errorf("both files produced the same check name %q - they must be separable", a)
	}
}

// Deployment, StatefulSet, DaemonSet, ReplicaSet and Job all place the pod spec
// at $.spec.template.spec - ONE path covers them. CronJob nests it under
// jobTemplate, so a relation reaching into pod internals must carry BOTH
// spellings. A path matching nothing on a kind contributes nothing and is not
// an error, which is what makes listing both safe - and what makes listing only
// one SILENTLY wrong.
func TestRelationCoversCronJobPodSpecPath(t *testing.T) {
	cronjob := func(name, portName string) Doc {
		return Doc{Kind: "CronJob", Name: name, Body: map[string]interface{}{
			"kind":     "CronJob",
			"metadata": map[string]interface{}{"name": name},
			"spec": map[string]interface{}{"jobTemplate": map[string]interface{}{
				"spec": map[string]interface{}{"template": map[string]interface{}{
					"spec": map[string]interface{}{"containers": []interface{}{
						map[string]interface{}{"name": "job", "ports": []interface{}{
							map[string]interface{}{"name": portName}}}}}}}}}}}
	}
	m := Manifests{
		svc("web", "http"), svc("batch", "metrics"),
		workload("Deployment", "web-dep", "http"),
		cronjob("nightly", "metrics"),
	}

	// One spelling only: the CronJob contributes nothing, so the batch Service's
	// port looks unresolved. Silently wrong, not loudly wrong.
	oneSpelling := Relation{Name: "R", Condition: CondSubset,
		From: Selector{Kinds: StringList{"Service"}, Path: "$.spec.ports[*].targetPort"},
		To: Selector{Kinds: StringList{"Deployment", "CronJob"},
			Path: "$.spec.template.spec.containers[*].ports[*].name"}}
	if res := RunRelation(oneSpelling, m); res.Passed {
		t.Fatal("one path spelling must NOT cover a CronJob - this is the trap the test below closes")
	}

	bothSpellings := oneSpelling
	bothSpellings.To.Path = ""
	bothSpellings.To.Paths = StringList{
		"$.spec.template.spec.containers[*].ports[*].name",
		"$.spec.jobTemplate.spec.template.spec.containers[*].ports[*].name",
	}
	if res := RunRelation(bothSpellings, m); !res.Passed {
		t.Errorf("both spellings must cover Deployment and CronJob together: %s", res.Message)
	}
}
