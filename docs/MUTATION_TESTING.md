# Mutation testing

*Why this suite deliberately breaks the chart, and what that buys.*

This is the **why**. For the mechanics — how to run one, how to add one, the
current table — see [`tools/mutate/README.md`](../tools/mutate/README.md).

---

## 1. The problem it solves

A suite reporting **245 checks: 238 passed** tells you the checks that ran,
passed. It tells you nothing about **coverage you no longer have**.

That is not a hypothetical. Three things silently turn a check into decoration:

* **The path stops matching.** A chart is refactored, `spec.template.spec` moves,
  and the check now points at nothing. (This suite fails such a check — see
  §7 — but that guard is itself a thing worth proving.)
* **The check is removed, or switched off, and nobody notices.** One line in
  `tests.yaml` or one entry in `disabled:`.
* **Both sides read the same value.** A cross-check whose two elements resolve to
  the same location compares a value with itself. It can never fail.

In every case the suite goes green and *stays* green. **A passing test suite
cannot detect its own blind spots** — that is a structural limit, not an
oversight. Something outside the suite has to ask the question.

### Measured, not asserted

Here is the gap, on this repo. The chart was broken for real
(`collector.logLevel` pinned to `debug`, which the policy forbids), then the
suite was run twice:

| chart | `tests.yaml` | suite result |
|---|---|---|
| broken | check present | `245 checks: 237 passed, **8 failed**` — names `CollectorLogLevelNotTooVerbose` |
| broken | that one check deleted | `244 checks: 237 passed, **7 failed**` — defect **not mentioned** |

Seven is the deliberate-reds baseline (§7). So the second run is
**byte-for-byte indistinguishable from a healthy chart**. The defect is still
there. The suite has nothing to say about it, and never will.

Mutation testing is the thing that notices:

```
NOT CAUGHT: collector log level pinned to a too-verbose value
  Nothing went red, so this chart fact is unprotected.
  Either add a check for it, or drop this mutation knowingly.
```

---

## 2. The idea

> Break the chart on purpose. If no check goes red, that check does not work.

The logic is a contrapositive and it is airtight:

* A check for fact *F* claims: *"if F is violated, I fail."*
* So violate *F*.
* If the check still passes, its claim is false. **No further argument is
  needed** — not code review, not reasoning about the path expression, not
  "it looks right". The check has been shown not to do what it says.

This is the only technique here that produces evidence about a check rather than
about the chart. Everything else in the suite tests the chart.

---

## 3. What it is *not*

Worth stating plainly, because the name misleads people who have met the
academic version:

* **Not random fuzzing.** Every mutation is a hand-chosen, meaningful breakage
  that a human could plausibly commit — a renamed port, an unpinned tag, a
  replica count outside the band. Random byte-flipping in a Helm template
  mostly produces YAML that will not parse, which tests nothing.
* **Not a coverage percentage.** There is no "mutation score" target here. Nine
  mutations against 245 checks is a *sample*, deliberately.
* **Not automatic mutant generation.** The table is written by hand. That is a
  feature: each row encodes a specific belief about what the chart must
  guarantee, in the words of the person who had that belief (`breaks:`).

---

## 4. Advantages

### 4.1 It is the only evidence that a check works

Everything else is a proxy. That a check is *written* says nothing. That it
*passes* says nothing — a check that cannot fail also passes. That it *looks*
correct in review says nothing, because the failure modes above are all
invisible in a diff of `tests.yaml`.

A mutation that goes red is a demonstration.

### 4.2 It converts a claim into a test

When per-kind expansion was added to this suite, the claim was "checks now cover
StatefulSets and DaemonSets, not just the Deployment." Prose. Two mutations were
added that break a **non-Deployment** workload, and each was caught by *exactly*
the new per-kind variant and nothing else:

```
statefulset_image_tag   caught by: ContainerImageTagIsPinned/StatefulSet, ContainerImage/StatefulSet, ...
daemonset_image_tag     caught by: ContainerImageTagIsPinned/DaemonSet,   ContainerImage/DaemonSet,   ...
```

"Nothing else" is the load-bearing part: it proves **no pre-existing check
covered those kinds**, so the change closed a real gap rather than adding
redundancy. Before it, the suite was fully green while two of the three
workloads went unexamined.

That claim is now a test. It cannot rot silently.

### 4.3 It finds *absent* checks, which nothing else can

Reviewing `tests.yaml` shows you the checks that exist. It is very hard to
notice the check that was never written. A mutation states the requirement
independently of the suite — "the collector must not log at debug" — and asks
whether *anything* enforces it. `NOT CAUGHT` names a hole in the policy, not a
bug in the code.

### 4.4 It detects checks that pass for the wrong reason

A mutation lists the checks that **must** go red:

```go
expected: []string{"CollectorLogLevelNotTooVerbose"},
```

If the mutation is caught, but by something *else*, the run still fails:

```
X was expected to catch "..." but stayed green.
  Either the check is weaker than it looks, or this expectation is wrong.
  What did catch it: <other names>
```

This is the subtle one. Overall coverage looks fine — something went red — yet
the check that *claims* this responsibility has quietly stopped doing it. Only
naming the expected catcher surfaces that.

### 4.5 It maps overlapping coverage, for free

The `caught by` list is a coverage map you did not have to write. From the
current run:

| mutation | caught by |
|---|---|
| `run_as_root` | `ContainerRunAsNonRoot/Deployment` **and** `standard/…/securityContext.runAsNonRoot` |
| `service_port_name` | 6 checks, explicit and dynamic |
| `collector_log_level` | `CollectorLogLevelNotTooVerbose` — **one check, no backup** |

`run_as_root` being caught by both an explicit check and an auto-generated one
from `standards.yaml` is the two mechanisms independently agreeing — good.

`collector_log_level` having exactly one catcher is a *single point of failure*
worth knowing: delete that one line and the guarantee is gone with no warning.
That is precisely the deletion demonstrated in §1.

### 4.6 It keeps the suite honest as the chart changes

A mutation whose `find:` text no longer exists **fails loudly**:

```
does not apply - this text is not in deployment.yaml
```

rather than being reported as "not caught". A mutation that never happened must
never look like a pass. This turns chart drift into a visible failure instead of
a quietly weakening test suite.

### 4.7 It is cheap

Nine mutations take about six seconds. Each is four lines of table. The cost of
*not* having it is a suite that reports green while protecting nothing — and by
construction, you will not find out from the suite.

---

## 5. What mutating specifically buys, versus the alternatives

| technique | tests | catches a check that cannot fail? |
|---|---|---|
| running the suite | the **chart** | **No** — a broken check reports pass |
| engine unit tests (53 here) | the **harness**: path evaluation, values precedence, expansion | No — they never see your checks |
| `cmd/validate` | the **shape** of `tests.yaml`: unknown conditions, missing expectations | No — a well-formed check can still be vacuous |
| code review of `tests.yaml` | intent | Rarely — the failure modes are invisible in a diff |
| the deliberate reds (§7) | the **machinery** end-to-end | Partly — proves failures are still reported *at all* |
| **mutation testing** | the **checks themselves** | **Yes — this is the only one** |

They are complements, not substitutes. Each layer tests the layer below it, and
mutation testing is the top of that stack.

---

## 6. The two rules

### Mutate the chart, never the suite

Editing `tests.yaml` to make a check fail proves only that you can edit
`tests.yaml`. The chart is the thing under test; the suite is the instrument.
Adjusting the instrument until it reads what you want is the opposite of
measuring.

### One change per mutation

Two simultaneous breakages cannot tell you which check caught which, and a
mutation caught "by accident" — because the second change tripped an unrelated
check — reads as coverage you do not have.

---

## 7. How it reads the results

Mutation testing needs a baseline, because this suite has **7 deliberately
failing checks** on the *unmutated* chart: four guardrails encoding limits the
sample chart violates on purpose, and one real chart defect reported against
each of the three workload kinds it affects.

Those 7 are subtracted before anything is judged. Without that, every mutation
would look like a kill.

The reds also serve their own purpose: they are a permanent, live proof that the
machinery still reports failures. **If this suite ever goes fully green,
something stopped being checked.**

| result | meaning |
|---|---|
| `caught by: <names>` | detected. Extra names are fine and worth reading — they show overlapping coverage |
| `NOT CAUGHT` | **the interesting one.** Nothing went red; that chart fact is unprotected |
| `X was expected to catch … but stayed green` | X is weaker than you thought, or the expectation is wrong. Both are worth knowing |
| `does not apply - this text is not in <file>` | the chart moved and the mutation is stale — fails loudly, never silently |
| `cannot judge this mutation: … disabled by config.yaml` | see §9 |

---

## 8. Choosing good mutations

A mutation is worth adding when a **human could plausibly make that change** and
it would break something real in production. Ranked by value:

1. **Cross-resource agreements.** A Service port renamed, a Route retargeted, a
   probe port moved away from the collector's health endpoint. These are the
   defects `helm lint` and `helm template` both pass, and they are what this
   suite exists for.
2. **Policy limits.** A replica count outside the band, an unpinned image tag, a
   container allowed to run as root.
3. **Per-kind coverage.** Break the StatefulSet, not the Deployment — that is
   how you find out whether a check really reaches every workload the chart
   deploys, or only the first one.

Deliberately **not** worth adding: anything that makes the template fail to
parse. `helm template` errors before any check runs, everything "fails", and the
result distinguishes nothing.

Set `expected:` to the check that *claims* this responsibility — not to every
check that happens to fire. That is what makes §4.4 work.

---

## 9. Limits, stated honestly

* **It is a sample, not a proof.** Nine mutations do not validate 245 checks.
  They validate nine facts. Every mutation you add is a fact moved from
  "believed" to "demonstrated", and extending the table is the cheapest way to
  raise confidence in this suite.
* **It cannot find a requirement nobody thought of.** If no one ever considered
  that the collector's TLS setting matters, there is no mutation for it and no
  check for it. Mutation testing measures the checks against *your* stated
  beliefs, not against reality.
* **It is OFF by default** (`mutationTests: false`), because it renders the
  chart once per mutation and tests the CHECKS rather than the chart. A run with
  it off says `disabled (config)` rather than passing quietly - a green build
  should never be mistaken for "the checks were validated".
* **A narrow `only:` makes it unable to answer.** Demo mode ships a whitelist,
  which switches off the checks the mutations depend on. Those mutations now
  **skip and say so**, rather than reporting `NOT CAUGHT` — which would claim a
  chart fact is unprotected when it is merely unchecked. A wrong red would
  undermine the one signal this tool exists to give. Set `only: []` to run
  mutation testing properly.
* **It measures the suite, not the cluster.** A check can be genuinely working
  and still be asserting the wrong thing. Mutation testing proves the check
  fires; it cannot prove the requirement is correct.

---

## 10. Where things stand

Nine mutations, all caught, on the full suite (`only: []`):

| # | breaks | caught by |
|---|---|---|
| 1 | Service health port vs collector `health_check` endpoint | `ServiceHealthPortMatchesCollectorHealthPort`, `ServicePortNumbers`, `standard/HealthEndpointHasAServiceEntry` |
| 2 | replica count outside the allowed band | `WorkloadReplicas/Deployment`, `WorkloadReplicasInRange/Deployment`, `ValuesFilesDriveReplicaCount/Deployment` |
| 3 | Service app port renamed | 6 checks, incl. `RouteTargetPortIsAServicePortName` and one dynamic |
| 4 | workload name breaks the release-name convention | `WorkloadName/Deployment`, `PrimaryWorkloadDisambiguated/Deployment` |
| 5 | collector log level too verbose | `CollectorLogLevelNotTooVerbose` — **sole catcher** |
| 6 | image tag unpinned to `:latest` (Deployment) | 4 checks, all `/Deployment` |
| 7 | the StatefulSet floats on `:latest` | 4 checks, all `/StatefulSet` |
| 8 | the DaemonSet floats on `:latest` | 4 checks, all `/DaemonSet` |
| 9 | container allowed to run as root | `ContainerRunAsNonRoot/Deployment` **and** `standard/…/runAsNonRoot` |

Rows 6–8 are the same defect on three different workloads, each caught by that
kind's own checks and no other. That is per-kind expansion demonstrated rather
than described.

```bash
cd schemacheck
# needs mutationTests: true (or HELM_TEST_MUTATIONS=1) AND only: [] in config.yaml
HELM_TEST_MUTATIONS=1 go test -run TestMutations -v
go test -short                     # skip them; they render once per mutation
```

---

## See also

* [`tools/mutate/README.md`](../tools/mutate/README.md) — running, adding, the table
* [`docs/TECHNICAL_DESIGN.md`](TECHNICAL_DESIGN.md) §3 — *a check that cannot fail
  is worse than no check*, the rule this all serves
* [`docs/HOWTO.md`](HOWTO.md) — *Checking that the checks work*
