# Phase 3: Deployment Testing and Runtime Validation

## Overview

Phase 3 expands ktest with **deployment tests** that require actual Kubernetes clusters. These tests validate:

- **Runtime behavior**: Actual pod execution, networking, RBAC enforcement
- **Health & connectivity**: Probe endpoints, service routing, ingress paths
- **Security enforcement**: Security context, capabilities, network policies
- **Resource management**: Limits enforcement, OOMKill triggers
- **Observability**: Logging, metrics, distributed tracing

## Test Framework Integration

Phase 3 supports **multiple testing frameworks**:

| Framework | Scope | Language | Use Case | RHEL Support |
|-----------|-------|----------|----------|--------------|
| **terratest** (Go) | Deployment + cluster validation | Go | Integration tests, cluster setup | ✓ Excellent |
| **KUTTL** | Declarative K8s testing | YAML | Acceptance tests, GitOps validation | ✓ Native |
| **Chainsaw** | Modern E2E testing | YAML | Workflow validation, complex scenarios | ✓ Excellent |
| **Podman tests** | Container inspection | Bash | Image validation, RHEL native | ✓ Primary |
| **Docker tests** | Container inspection | Bash | Cross-platform compatibility | ✓ Alternative |

---

## Phase 3 Test Categories

### Category 1: Connectivity & Networking (10 tests)

Tests that verify network connectivity and service routing.

```
probe_connectivity_validation          - Probes reach actual endpoints
service_endpoint_reachability          - Service routes to pod IPs
container_startup_time                 - Pod Ready within timeout
volume_mount_permissions               - Volumes accessible by UID/GID
security_context_enforcement           - Security settings enforced
rbac_permissions_enforced              - ServiceAccount auth enforced
env_var_injection_verified             - Env vars present in container
secret_mount_accessibility             - Secrets mounted correctly
network_policy_enforcement             - NetworkPolicy ingress/egress enforced
resource_limits_respected              - Memory/CPU limits enforced
```

### Category 2: Application Behavior (8 tests)

Tests validating actual application functionality.

```
application_readiness_endpoint         - /ready returns 200
application_liveness_endpoint          - /healthz returns 200
application_metrics_endpoint           - /metrics valid Prometheus format
application_logging_functional         - Logs readable via kubectl logs
application_config_reloading           - ConfigMap changes propagate
graceful_shutdown                      - SIGTERM handled cleanly
sidecar_injection_applied              - Sidecars injected and running
init_container_completion              - Init containers complete successfully
```

### Category 3: Container Testing (20 tests)

Tests using podman/docker for image validation without cluster.

**Podman/Docker Common Tests** (`tests/container-podman` and `tests/container-docker`):

1. **test-image-inspection.sh** - 10 tests per image:
   - Image pullable
   - Valid architecture (amd64, arm64, ppc64le, s390x)
   - Required labels present
   - USER directive (root vs non-root)
   - Exposed ports documented
   - ENTRYPOINT and CMD defined
   - VOLUME declarations
   - Container startup (smoke test)
   - Layer count validation
   - Image size validation

---

## Directory Structure

```
k8s_work/testing/
├── pkg/tests/common/deploy/          # Go deployment tests
│   ├── connectivity.go                # 10 connectivity tests
│   └── application.go                 # 8 application tests
│
├── tests/
│   ├── container-podman/             # Podman tests (RHEL native)
│   │   ├── test-image-inspection.sh
│   │   ├── test-runtime-behavior.sh
│   │   └── Makefile
│   │
│   ├── container-docker/             # Docker tests (alternative)
│   │   ├── test-image-inspection.sh
│   │   ├── test-runtime-behavior.sh
│   │   └── Makefile
│   │
│   ├── kuttl/                        # KUTTL declarative tests
│   │   ├── otel-collector-probe-validation.yaml
│   │   ├── otel-collector-rbac.yaml
│   │   └── otel-collector-networking.yaml
│   │
│   └── chainsaw/                     # Chainsaw E2E tests
│       ├── otel-collector-deployment-test.yaml
│       ├── otel-collector-security-test.yaml
│       └── otel-collector-performance-test.yaml
│
└── docs/
    ├── SETUP-RHEL.md                 # RHEL environment setup
    ├── PHASE3.md                     # This file
    └── PHASE3-OTEL.md               # OTel-specific Phase 3 guide
```

---

## Phase 3 Test Matrix

| Test | Framework | Type | RHEL | Cluster | Deploy | Runtime |
|------|-----------|------|------|---------|--------|---------|
| probe_connectivity_validation | terratest | Go | ✓ | Req | Req | Req |
| service_endpoint_reachability | terratest | Go | ✓ | Req | Req | Req |
| container_startup_time | terratest | Go | ✓ | Req | Req | Req |
| volume_mount_permissions | terratest | Go | ✓ | Req | Req | Req |
| security_context_enforcement | terratest | Go | ✓ | Req | Req | Req |
| rbac_permissions_enforced | terratest | Go | ✓ | Req | Req | Req |
| env_var_injection_verified | terratest | Go | ✓ | Req | Req | Req |
| secret_mount_accessibility | terratest | Go | ✓ | Req | Req | Req |
| network_policy_enforcement | terratest | Go | ✓ | Req | Req | Req |
| resource_limits_respected | terratest | Go | ✓ | Req | Req | Req |
| application_readiness_endpoint | terratest | Go | ✓ | Req | Req | Req |
| application_liveness_endpoint | terratest | Go | ✓ | Req | Req | Req |
| application_metrics_endpoint | terratest | Go | ✓ | Req | Req | Req |
| application_logging_functional | terratest | Go | ✓ | Req | Req | Req |
| application_config_reloading | terratest | Go | ✓ | Req | Req | Req |
| graceful_shutdown | terratest | Go | ✓ | Req | Req | Req |
| sidecar_injection_applied | terratest | Go | ✓ | Req | Req | Req |
| init_container_completion | terratest | Go | ✓ | Req | Req | Req |
| Image pullable | podman/docker | Bash | ✓ | - | - | Partial |
| Image architecture | podman/docker | Bash | ✓ | - | - | Partial |
| Image labels | podman/docker | Bash | ✓ | - | - | Partial |
| Image user | podman/docker | Bash | ✓ | - | - | Partial |
| Image ports | podman/docker | Bash | ✓ | - | - | Partial |
| Image entrypoint | podman/docker | Bash | ✓ | - | - | Partial |
| Image volumes | podman/docker | Bash | ✓ | - | - | Partial |
| Container startup | podman/docker | Bash | ✓ | - | - | Partial |
| Image history | podman/docker | Bash | ✓ | - | - | Partial |
| Image size | podman/docker | Bash | ✓ | - | - | Partial |

---

## Running Phase 3 Tests

### 1. Container Image Tests (No Cluster Required)

#### Podman (RHEL Native)
```bash
# Run all podman tests
cd tests/container-podman
chmod +x test-image-inspection.sh
./test-image-inspection.sh otel/opentelemetry-collector:0.88.0

# Run specific test
./test-image-inspection.sh otel/opentelemetry-collector:0.88.0 architecture

# Run with custom image
./test-image-inspection.sh my-registry.io/my-app:v1.0.0 all
```

#### Docker (Alternative)
```bash
# Run all docker tests
cd tests/container-docker
chmod +x test-image-inspection.sh
./test-image-inspection.sh otel/opentelemetry-collector:0.88.0
```

### 2. Go Deployment Tests (Cluster Required)

```bash
# Start Kubernetes cluster
kind create cluster --name phase3-test

# Run Go deployment tests
./bin/ktest -config configs/examples/otel-collector-phase3.yaml -category deploy

# Run specific deployment test
./bin/ktest -config configs/examples/otel-collector-phase3.yaml -run probe_connectivity_validation
```

### 3. KUTTL Tests (Cluster Required)

```bash
# Ensure cluster is running
kubectl cluster-info

# Run KUTTL tests
kubectl kuttl test --config kuttl-test.yaml

# Run specific test
kubectl kuttl test --test otel-collector-probe-validation

# Show logs on failure
kubectl kuttl test --config kuttl-test.yaml --suppress-log=false
```

### 4. Chainsaw Tests (Cluster Required)

```bash
# Run all chainsaw tests
chainsaw test tests/chainsaw/

# Run specific test
chainsaw test tests/chainsaw/otel-collector-deployment-test.yaml

# Parallel execution
chainsaw test tests/chainsaw/ --parallel 4

# Generate report
chainsaw test tests/chainsaw/ --report json > results.json
```

### 5. Complete Test Suite

```bash
#!/bin/bash
set -e

echo "Phase 3: Complete Test Suite"

# 1. Container tests (podman)
echo "=== Running container image tests (podman) ==="
cd tests/container-podman
./test-image-inspection.sh otel/opentelemetry-collector:0.88.0

# 2. Start cluster
echo "=== Starting Kubernetes cluster ==="
kind create cluster --name phase3-test

# 3. Go deployment tests
echo "=== Running Go deployment tests ==="
../bin/ktest -config ../configs/examples/otel-collector-phase3.yaml -category deploy

# 4. KUTTL tests
echo "=== Running KUTTL tests ==="
cd ../tests/kuttl
kubectl kuttl test

# 5. Chainsaw tests
echo "=== Running Chainsaw tests ==="
cd ../chainsaw
chainsaw test

# 6. Cleanup
echo "=== Cleanup ==="
kind delete cluster --name phase3-test

echo "=== All Phase 3 tests completed ==="
```

---

## OTel Collector Phase 3 Configuration

### Example: Full Phase 3 Test Suite for OTel Collector

```yaml
suite_name: "otel-collector-phase3"
app: "otel-collector"
environment: "kubernetes"
engine: "terratest"

helm:
  chart_path: "./charts/opentelemetry-collector"
  release_name: "otel-collector"
  namespace: "otel-system"

tests:
  # Phase 1 & 2 tests (no-deploy)
  no_deploy:
    - id: image_architecture_compatibility
    - id: distroless_image_compatibility
    - id: health_endpoint_vs_probes
    # ... additional phase 1-2 tests

  # Phase 3 tests (deploy)
  deploy:
    # Connectivity tests
    - id: probe_connectivity_validation
    - id: service_endpoint_reachability
    - id: container_startup_time
    
    # Application behavior tests
    - id: application_readiness_endpoint
    - id: application_liveness_endpoint
    - id: application_metrics_endpoint
    - id: application_logging_functional
    
    # Security tests
    - id: security_context_enforcement
    - id: rbac_permissions_enforced
    
    # Resource tests
    - id: resource_limits_respected
    - id: volume_mount_permissions

app_params:
  # ... phase 1-2 parameters
  
  # Phase 3 parameters
  probe_connectivity_validation:
    timeout: 30s
    retry_count: 3
  
  application_readiness_endpoint:
    path: "/ready"
    port: 13133
    expected_status: 200
  
  application_liveness_endpoint:
    path: "/healthz"
    port: 13133
    expected_status: 200
```

---

## Common Phase 3 Failures

| Test | Failure | Root Cause | Fix |
|------|---------|-----------|-----|
| probe_connectivity_validation | Timeout reaching endpoint | Pod not running or port not exposed | Check pod status, verify service, check logs |
| service_endpoint_reachability | Connection refused | Service selector doesn't match | Verify labels, check selector |
| container_startup_time | Timeout on Ready | Probe failure or long startup | Increase initialDelaySeconds, check logs |
| rbac_permissions_enforced | Access denied | Missing ClusterRole/Role | Add required permissions to RBAC |
| env_var_injection_verified | Env var missing | ConfigMap/Secret not mounted | Verify ConfigMap exists, check volumeMount |
| security_context_enforcement | Write permission denied | readOnlyRootFilesystem enforced | Mount emptyDir for writable paths |
| resource_limits_respected | Pod OOMKilled | Memory limit too low | Increase memory limit or optimize app |
| network_policy_enforcement | Connection timeout | NetworkPolicy blocking traffic | Update network policy rules |

---

## Phase Progression

```
Phase 1: Static Validation (no cluster needed)
  ↓
Phase 2: Advanced Static (architecture, distroless, health endpoints)
  ↓
Phase 3: Deployment Testing (live cluster required)
  ├─→ Container tests (podman/docker)
  ├─→ Go deployment tests (terratest)
  ├─→ KUTTL declarative tests
  └─→ Chainsaw E2E tests
  ↓
Phase 4: Performance Testing (load testing, latency)
  ↓
Phase 5: Observability Validation (metrics, tracing, logging)
```

---

## RHEL-Specific Considerations

### Podman vs Docker

| Aspect | Podman | Docker |
|--------|--------|--------|
| **RHEL Native** | ✓ Built-in | ✗ Requires EPEL |
| **Rootless** | ✓ Default | ⚠ Complex setup |
| **Systemd** | ✓ Native integration | ⚠ Workarounds needed |
| **Stability** | ✓ Stable in RHEL 9 | ✓ Stable |
| **Performance** | ✓ Equivalent | ✓ Equivalent |

**Recommendation**: Use podman as primary, docker as alternative.

### SELinux Considerations

```bash
# Check SELinux status
getenforce

# If enforcing, configure for containers
sudo semanage fcontext -a -t container_file_t "/var/lib/containers(/.*)?"
sudo restorecon -R /var/lib/containers

# Check container context
podman run --rm alpine id -Z
```

---

## Troubleshooting Phase 3

### Container Tests Fail

```bash
# Verify podman/docker
podman system info
docker info

# Check registry access
podman login quay.io
docker login quay.io

# Manually pull image
podman pull otel/opentelemetry-collector:0.88.0
docker pull otel/opentelemetry-collector:0.88.0
```

### Cluster Tests Timeout

```bash
# Check cluster health
kubectl cluster-info
kubectl get nodes
kubectl get pods -A

# Check resource availability
kubectl top nodes
kubectl top pods -A

# Increase test timeout
# Edit test configuration or use environment variable
export TEST_TIMEOUT=60s
```

### Probe Tests Fail

```bash
# Port-forward and test manually
kubectl port-forward -n otel-system pod/otel-collector 13133:13133

# In another terminal
curl http://localhost:13133/healthz

# Check pod logs
kubectl logs -n otel-system deployment/otel-collector
```

---

## Best Practices

✓ **Always run container tests first** (no cluster overhead)  
✓ **Use RHEL-native podman** over docker when possible  
✓ **Organize tests by framework** (separate directories)  
✓ **Document custom test parameters** in app_params  
✓ **Use meaningful error messages** in test scripts  
✓ **Clean up resources** after each test run  
✓ **Monitor cluster resources** during long test runs  
✓ **Run tests in CI/CD pipeline** for regression prevention  

---

## Next Steps

1. Set up RHEL environment (see [SETUP-RHEL.md](./SETUP-RHEL.md))
2. Run container image tests (no cluster needed)
3. Deploy test cluster (kind, minikube, or OKD)
4. Run Go deployment tests
5. Run KUTTL and Chainsaw tests
6. Analyze results and optimize
7. Integrate into CI/CD pipeline

---

## Additional Resources

- [SETUP-RHEL.md](./SETUP-RHEL.md) - Complete RHEL environment setup
- [PHASE3-OTEL.md](./PHASE3-OTEL.md) - OTel Collector Phase 3 specifics
- [Terratest Documentation](https://terratest.gruntwork.io/)
- [KUTTL Documentation](https://kuttl.dev/)
- [Chainsaw Documentation](https://kyverno.github.io/chainsaw/)
- [Podman Documentation](https://docs.podman.io/)
- [Docker Documentation](https://docs.docker.com/)

---

## Support & Issues

For issues with Phase 3 testing:

1. Check [SETUP-RHEL.md](./SETUP-RHEL.md) Troubleshooting section
2. Review test logs and pod events
3. Validate configuration against examples
4. Test individual components in isolation
5. Report issues with test output and environment details
