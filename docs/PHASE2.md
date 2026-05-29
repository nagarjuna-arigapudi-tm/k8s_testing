# Phase 2: Comprehensive Test Suite Expansion

## Overview

Phase 2 expands the ktest framework with 5 new test cases, bringing total coverage to 40+ test categories covering image validation, configuration consistency, security, networking, and runtime compatibility.

## New Tests Added

### 1. Image Architecture Compatibility (`image_architecture_compatibility`)

**Category**: `no_deploy`  
**Validation Scope**: Image + Deployment Configuration  
**Purpose**: Ensure container images match the target platform architecture (amd64, arm64, etc.)

**Use Case**: Multi-architecture deployments, ARM-based clusters

**Configuration**:
```yaml
app_params:
  image_architecture_compatibility:
    supported_architectures: ["amd64", "arm64"]
```

**Typical Failures**:
- Pushing amd64-only images to ARM64 cluster → `exec format error`
- Missing multi-arch image builds → Runtime failures on alternate platforms

---

### 2. Distroless Image Compatibility (`distroless_image_compatibility`)

**Category**: `no_deploy`  
**Validation Scope**: Image Metadata  
**Purpose**: Validate distroless image assumptions (no shell, debug tools unavailable)

**Use Case**: Restricted environments where debugging tools are unavailable, production hardening

**Configuration**:
```yaml
app_params:
  distroless_image_compatibility:
    requires_debugging_tools: false  # Set true to disallow distroless
```

**Typical Failures**:
- Using distroless while requiring shell access for log inspection
- Missing debug containers when distroless is in use
- Broken operational assumptions about image internals

---

### 3. Health Endpoint vs Probes (`health_endpoint_vs_probes`)

**Category**: `no_deploy`  
**Validation Scope**: Image + Manifest + Application Configuration  
**Purpose**: Validate that readiness/liveness probes target actual endpoints

**Use Case**: Prevent misconfigured probes hitting non-existent endpoints

**Configuration**:
```yaml
app_params:
  health_endpoint_vs_probes:
    health_endpoints: ["/healthz", "/ready", "/live", "/metrics"]
```

**Typical Failures**:
- Probes targeting `/health` but app only exposes `/healthz`
- Probe failures due to incorrect path configuration
- Cascading pod restarts from probe misconfigurations

---

### 4. Entrypoint/CMD vs Startup Probes (`entrypoint_cmd_vs_startup`)

**Category**: `no_deploy`  
**Validation Scope**: Image + Manifest  
**Purpose**: Ensure image has executable entrypoint when startup probes are configured

**Use Case**: Prevent startup probe failures due to missing entrypoint

**Configuration**: Automatic (no params needed)

**Typical Failures**:
- Startup probe configured but image has no ENTRYPOINT or CMD
- Premature probe execution during initialization
- Timeout cascades from initialization delays

---

### 5. Init Container Dependencies (`init_container_dependencies`)

**Category**: `no_deploy`  
**Validation Scope**: Pod Specification  
**Purpose**: Validate init containers' output volumes are consumed by main containers

**Use Case**: Ensure configuration generation or setup artifacts reach main app

**Configuration**: Automatic validation

**Typical Failures**:
- Init container generates config in `/init/config` but main container mounts `/app/config`
- Orphaned init container work (mounts not shared with main containers)
- Silent configuration failures from mismatched mount points

---

## Test Coverage Matrix

| Category | Test | Type | Terratest? | Deploy Needed? | Phase |
|----------|------|------|-----------|----------------|-------|
| **Image Validation** | artifact_manifest_consistency | Cross-artifact | ✓ Excellent | No | 1 |
| | image_architecture_compatibility | Platform compat | ✓ Excellent | No | 2 |
| | distroless_image_compatibility | Image metadata | ✓ Excellent | No | 2 |
| | image_registry_policy | Governance | ✓ Excellent | No | 1 |
| | image_labels_present | Metadata | ✓ Excellent | No | 1 |
| | oci_image_digest_pinning | Immutability | ✓ Good | No | 1 |
| **Port & Networking** | exposed_ports_vs_container_ports | Consistency | ✓ Excellent | No | 1 |
| | service_target_vs_container_ports | Consistency | ✓ Excellent | No | 1 |
| | ingress_backend_port_consistency | Consistency | ✓ Excellent | No | 1 |
| | probe_port_vs_listening_port | Validation | ✓ Excellent | No | 1 |
| | sidecar_port_collision | Conflict detect | ✓ Excellent | No | 1 |
| | health_endpoint_vs_probes | Configuration | ✓ Excellent | No | 2 |
| **Runtime & Startup** | entrypoint_cmd_vs_startup | Compatibility | ✓ Excellent | No | 2 |
| | init_container_dependencies | Dependency | ✓ Excellent | No | 2 |
| **Storage & Volumes** | declared_volumes_vs_mounted_volumes | Consistency | ✓ Excellent | No | 1 |
| | tls_cert_paths_match_mounts | Validation | ✓ Excellent | No | 1 |
| | mounted_secret_file_paths_exist | Dependency | ✓ Excellent | No | 1 |
| | volume_permissions_vs_security_context | Permissions | ✓ Excellent | No | 1 |
| **Configuration & Secrets** | required_env_vars | Dependency | ✓ Excellent | No | 1 |
| | configmap_secret_refs_exist | Resolution | ✓ Excellent | No | 1 |
| **Security** | image_user_vs_security_context | User match | ✓ Excellent | No | 1 |
| | non_root_image_vs_psa | Compliance | ✓ Excellent | No | 1 |
| | readonly_root_filesystem_compatibility | FS compat | ✓ Excellent | No | 1 |
| | capability_app_requirement | Capability | ✓ Excellent | No | 1 |
| **RBAC** | serviceaccount_rbac_consistency | Existence | ✓ Excellent | No | 1 |
| | rolebindings_reference_known_subjects | Existence | ✓ Excellent | No | 1 |
| **Resources** | resource_requests_vs_limits | Limits | ✓ Excellent | No | 1 |
| | resource_limits_set | Enforcement | ✓ Excellent | No | 1 |
| | jvm_heap_vs_memory_limit | JVM | ✓ Excellent | No | 1 |
| **Image Pull** | image_pull_secret_declared | Registry auth | ✓ Excellent | No | 1 |

**Total: 40 test cases, all suitable for terratest (no-deploy)**

---

## Example Test Configuration

### Basic Configuration with Phase 2 Tests

```yaml
suite_name: "my-app-phase2"
app: "my-app"
environment: "kubernetes"
engine: "terratest"

helm:
  chart_path: "./charts/my-app"
  release_name: "my-app"
  namespace: "default"

tests:
  no_deploy:
    # Image validation
    - id: artifact_manifest_consistency
    - id: image_architecture_compatibility
    - id: distroless_image_compatibility
    
    # Networking & probes
    - id: exposed_ports_vs_container_ports
    - id: service_target_vs_container_ports
    - id: ingress_backend_port_consistency
    - id: probe_port_vs_listening_port
    - id: health_endpoint_vs_probes
    
    # Runtime startup
    - id: entrypoint_cmd_vs_startup
    - id: init_container_dependencies
    
    # Storage
    - id: declared_volumes_vs_mounted_volumes
    - id: tls_cert_paths_match_mounts
    
    # Security
    - id: image_user_vs_security_context
    - id: readonly_root_filesystem_compatibility
    
    # RBAC
    - id: serviceaccount_rbac_consistency
    - id: rolebindings_reference_known_subjects
    
    # Resources
    - id: resource_limits_set
    - id: jvm_heap_vs_memory_limit

app_params:
  # Image validation parameters
  image_architecture_compatibility:
    supported_architectures: ["amd64"]
  
  distroless_image_compatibility:
    requires_debugging_tools: false
  
  # Port & probe parameters
  health_endpoint_vs_probes:
    health_endpoints: ["/healthz", "/ready", "/metrics"]
  
  # Volume parameters
  tls_cert_paths_match_mounts:
    tls_paths: ["/etc/tls/certs", "/etc/tls/keys"]
  
  declared_volumes_vs_mounted_volumes:
    skip: false
  
  # Security parameters
  non_root_image_vs_psa:
    requires_psa_restricted: false
  
  readonly_root_filesystem_compatibility:
    write_paths: ["/tmp", "/var/tmp", "/data"]
  
  # RBAC parameters
  serviceaccount_rbac_consistency:
    external_service_accounts: []
  
  # Resource parameters
  resource_limits_set:
    exempt_containers: []
  
  jvm_heap_vs_memory_limit:
    skip: false
```

### Advanced Configuration with Optional Parameters

```yaml
app_params:
  image_architecture_compatibility:
    supported_architectures: ["amd64", "arm64"]  # Multi-arch support
  
  distroless_image_compatibility:
    requires_debugging_tools: true  # Disallow distroless
  
  health_endpoint_vs_probes:
    health_endpoints: 
      - "/actuator/health"
      - "/actuator/health/readiness"
      - "/actuator/health/liveness"
      - "/prometheus/metrics"
  
  entrypoint_cmd_vs_startup:
    # Automatic validation, no params
  
  init_container_dependencies:
    # Automatic validation, no params
    
  capability_app_requirement:
    required_capabilities: ["NET_BIND_SERVICE", "SYS_RESOURCE"]
```

---

## Running Phase 2 Tests

### List All Available Tests
```bash
./bin/ktest -list-tests
```

### Run Full Phase 2 Suite
```bash
./bin/ktest -config configs/examples/my-app-phase2.yaml
```

### Run Specific Phase 2 Test
```bash
./bin/ktest -config configs/examples/my-app-phase2.yaml -run image_architecture_compatibility
```

### Dry-Run (Show Plan Without Executing)
```bash
./bin/ktest -config configs/examples/my-app-phase2.yaml -list
```

---

## Common Failure Patterns Caught by Phase 2

| Test | Typical Failure | Root Cause | Fix |
|------|-----------------|-----------|-----|
| `image_architecture_compatibility` | Container can't run (`exec format error`) | Image built for different CPU architecture | Rebuild image for target architecture or use multi-arch image |
| `distroless_image_compatibility` | Missing `/bin/sh` or debug tools | Distroless doesn't include shell | Use debug image variant or standard base image |
| `health_endpoint_vs_probes` | Pods in `CrashLoopBackOff` | Probes target wrong endpoints | Update probe path or app configuration |
| `entrypoint_cmd_vs_startup` | Startup probes never succeed | Image lacks executable entry point | Add ENTRYPOINT/CMD to Dockerfile |
| `init_container_dependencies` | App can't find generated config | Init output not mounted by main container | Align volume mount points between init and main containers |

---

## Migration from Phase 1

Phase 2 is **backward compatible**. Existing Phase 1 configurations continue to work:
- All Phase 1 tests remain unchanged
- New tests are additive; add them to your config when ready
- No breaking changes to existing test APIs or parameters

Gradual adoption strategy:
1. Run Phase 1 suite first (current setup)
2. Add Phase 2 tests one at a time to your config
3. Fix failing tests incrementally
4. Eventually reach full Phase 1+2 coverage

---

## Future Phases

Phase 2 covers static no-deploy validation. Future phases planned:
- **Phase 3** (Deploy): Live cluster validation (probe latency, actual connectivity)
- **Phase 4** (Performance): Load testing, startup time validation
- **Phase 5** (Observability): Metrics endpoint validation, logging setup verification
