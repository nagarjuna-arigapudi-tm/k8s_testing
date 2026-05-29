# Phase 2: OpenTelemetry Collector Testing

## Overview

Phase 2 for OpenTelemetry Collector adds critical validation tests for:
1. **Multi-architecture support** (amd64, arm64, ppc64le)
2. **Health endpoint validation** (specific to OTel health checks)
3. **Runtime startup alignment** (startup probes and initialization)
4. **Init container coordination** (sidecar and configuration setup)

## OTel Collector Specific Concerns

### Why These Tests Matter for OTel Collector

OTel Collector is stateless middleware that:
- Runs on diverse architectures (cloud, edge, serverless)
- Exposes multiple health endpoints (`/healthz`, `/ready`, `/metrics`)
- May use init containers for config generation or sidecar injection
- Requires specific RBAC for k8s attributes processor
- Can run with restricted pod security policies

---

## Phase 2 Tests for OTel Collector

### 1. Image Architecture Compatibility

**Why it matters for OTel**:
- OTel Collector needs to run on ARM64 edge devices and amd64 cloud
- Missing multi-arch builds cause silent fallback to single-arch
- Arm64 deployments fail with `exec format error` at runtime

**Configuration**:
```yaml
app_params:
  image_architecture_compatibility:
    supported_architectures:
      - "amd64"
      - "arm64"
      - "ppc64le"  # Optional: IBM Power Systems
```

**Validation**:
- Each image in chart has matching architecture available
- Build pipeline publishes all supported architectures
- Manifest list (FAT manifest) includes all targets

**Typical Failures**:
```
image otel/opentelemetry-collector:0.88.0@sha256:abc123... 
  architecture amd64 not in supported list [amd64, arm64]
```

**Fix**:
- Rebuild image or use official multi-arch image
- Verify manifest list includes all architectures
- Update supported_architectures if intentionally single-arch

---

### 2. Distroless Image Compatibility

**Why it matters for OTel**:
- OTel official images use distroless for security hardening
- Distroless lacks shell, curl, gdb, and other debug tools
- Operators may need debugging capability

**Configuration**:
```yaml
app_params:
  distroless_image_compatibility:
    requires_debugging_tools: false  # Distroless is OK
```

**Set to `true` if**:
- Your operational model requires `kubectl exec` with shell
- You need log inspection or runtime debugging
- Security policy allows non-distroless images

**Validation**:
- When `false`: Allow distroless (default, recommended)
- When `true`: Reject distroless, require debug variant

**Typical Failures**:
```
image otel/opentelemetry-collector:0.88.0: 
  distroless image incompatible with requires_debugging_tools=true
```

**Fix**:
- Use `otel/opentelemetry-collector:0.88.0-debug` variant
- Or set `requires_debugging_tools: false` to accept distroless
- Document debugging strategy for operations team

---

### 3. Health Endpoint vs Probes

**Why it matters for OTel**:
- OTel Collector exposes multiple health check paths
- Misconfigured probes cause cascading pod restarts
- Production stability depends on correct probe configuration

**Default OTel Health Endpoints**:
- `GET /healthz` - Liveness check (is component running?)
- `GET /ready` - Readiness check (is component ready for traffic?)
- `GET /metrics` - Prometheus metrics

**Configuration**:
```yaml
app_params:
  health_endpoint_vs_probes:
    health_endpoints:
      - "/healthz"
      - "/ready"
      - "/metrics"
```

**Pod Probe Configuration Example**:
```yaml
containers:
  - name: otel-collector
    livenessProbe:
      httpGet:
        path: /healthz
        port: 13133
      initialDelaySeconds: 1
    
    readinessProbe:
      httpGet:
        path: /ready
        port: 13133
      initialDelaySeconds: 5
```

**Validation**:
- All HTTPGet.path values in probes exist in health_endpoints
- Port 13133 is exposed as containerPort (health check port)
- probes reference correct service/endpoints

**Typical Failures**:
```
OTel Collector in CrashLoopBackOff
  Probe failure: GET /health → 404 Not Found
```

**Fix**:
- Change probe path to `/ready` (not `/health`)
- Verify port 13133 is declared as containerPort
- Check logs: `curl localhost:13133/ready`

---

### 4. Entrypoint/CMD vs Startup Probes

**Why it matters for OTel**:
- OTel Collector may need initialization time before health checks pass
- Startup probes allow extended initialization period
- Image must have executable entrypoint for probes to work

**OTel Collector Startup Sequence**:
1. Image entrypoint starts collector process
2. Receiver ports begin listening
3. Health check endpoint becomes available (`/ready` becomes true)
4. Collector ready for telemetry ingestion

**Configuration**:
```yaml
containers:
  - name: otel-collector
    startupProbe:
      httpGet:
        path: /ready
        port: 13133
      failureThreshold: 30
      periodSeconds: 1
```

**Validation**:
- Image has ENTRYPOINT and/or CMD defined
- Startup probe doesn't execute before entrypoint is set
- Failure threshold gives enough time for initialization

**Typical Failures**:
```
Container startup fails: no executable entry point
  Image otel/opentelemetry-collector has no ENTRYPOINT or CMD
```

**Fix**:
- Official images have ENTRYPOINT, no fix needed
- If custom image: ADD `ENTRYPOINT ["/otelcontribcol"]` to Dockerfile
- Verify image builds successfully

---

### 5. Init Container Dependencies

**Why it matters for OTel**:
- Init containers may generate OTel configuration
- Sidecar injectors may add sidecars before main container starts
- Configuration output must reach main container

**Example Pattern: Config Generation Init Container**:
```yaml
initContainers:
  - name: config-gen
    image: busybox:latest
    command: ['sh', '-c']
    args:
      - |
        cat > /config/otel-collector.yaml <<EOF
        receivers:
          otlp:
            protocols:
              grpc:
                endpoint: 0.0.0.0:4317
        exporters:
          logging: {}
        service:
          pipelines:
            traces:
              receivers: [otlp]
              exporters: [logging]
        EOF
    volumeMounts:
      - name: config-volume
        mountPath: /config

containers:
  - name: otel-collector
    volumeMounts:
      - name: config-volume
        mountPath: /etc/otel/config
```

**Validation**:
- Init container mounts `/config`
- Main container mounts `/config` (same volume)
- Configuration file exists at mounted path

**Typical Failures**:
```
OTel Collector fails to start: config file not found
  Init container writes to /config but collector expects /app/config
```

**Fix**:
- Align mount paths between init and main containers
- Verify volume names match in volumeMounts
- Test locally: `docker run -v config:/app busybox && cat config/file.yaml`

---

## OTel Collector Phase 2 Test Plan

### Minimal Configuration (Production Ready)
```yaml
suite_name: "otel-collector-phase2-minimal"
app: "otel-collector"

tests:
  no_deploy:
    # Essential for production
    - id: image_architecture_compatibility
    - id: health_endpoint_vs_probes
    - id: entrypoint_cmd_vs_startup
    - id: init_container_dependencies
    
    # OTel-specific validation
    - id: otel_pipelines_well_formed
    - id: otel_otlp_ports_present

app_params:
  image_architecture_compatibility:
    supported_architectures: ["amd64", "arm64"]
  
  health_endpoint_vs_probes:
    health_endpoints: ["/healthz", "/ready", "/metrics"]
```

### Comprehensive Configuration (All Phase 2)
```yaml
suite_name: "otel-collector-phase2-full"
app: "otel-collector"

# (See configs/examples/otel-collector-phase2.yaml for complete example)
```

---

## Running Phase 2 Tests for OTel Collector

### 1. List OTel Collector Tests
```bash
./bin/ktest -list-tests | grep otel
```

### 2. Run Phase 2 Suite
```bash
./bin/ktest -config configs/examples/otel-collector-phase2.yaml
```

### 3. Run Specific Phase 2 Test
```bash
./bin/ktest -config configs/examples/otel-collector-phase2.yaml \
  -run image_architecture_compatibility
```

### 4. Dry Run (Show Plan)
```bash
./bin/ktest -config configs/examples/otel-collector-phase2.yaml -list
```

### 5. Verbose Output
```bash
./bin/ktest -config configs/examples/otel-collector-phase2.yaml -v
```

---

## Common OTel Collector Phase 2 Failures

| Failure | Root Cause | Fix |
|---------|-----------|-----|
| `exec format error` | Image built for different architecture | Use multi-arch image or rebuild |
| `Pod CrashLoopBackOff` | Probe targets wrong path | Use `/ready`, not `/health` |
| `Startup probe failure` | Image lacks entrypoint | Verify ENTRYPOINT in Dockerfile |
| `Config not found` | Init container output not mounted | Align volumeMounts paths |
| `Distroless + need shell` | Incompatible image variant | Use `-debug` variant or allow distroless |

---

## Phase 1 vs Phase 2: OTel Collector

### Phase 1 (Existing)
- OTLP receiver port validation
- Pipeline structure validation
- Receiver/exporter existence checks
- Image digest pinning
- Container port declarations
- Service routing

### Phase 2 (New)
- **Architecture compatibility** (critical for edge/ARM64)
- **Health endpoint validation** (production stability)
- **Startup probe alignment** (initialization verification)
- **Init container coordination** (config generation, sidecars)
- **Distroless compatibility** (security hardening)

**Migration Strategy**:
1. Start with Phase 1 validation passing
2. Add Phase 2 architecture test (for multi-arch support)
3. Add Phase 2 health endpoints (for probe stability)
4. Add remaining Phase 2 tests incrementally
5. Reach full coverage for production hardening

---

## Best Practices for OTel Collector Helm Charts

✓ **Always specify supported architectures**
```yaml
app_params:
  image_architecture_compatibility:
    supported_architectures: ["amd64", "arm64"]
```

✓ **Document health endpoints**
```yaml
app_params:
  health_endpoint_vs_probes:
    health_endpoints: ["/healthz", "/ready"]
```

✓ **Use correct startup probe configuration**
```yaml
startupProbe:
  httpGet:
    path: /ready      # Not /healthz
    port: 13133       # Health check port
  failureThreshold: 30
  periodSeconds: 1
```

✓ **Enforce PSA compliance**
```yaml
app_params:
  non_root_image_vs_psa:
    requires_psa_restricted: true
```

✓ **Validate init container coordination**
```yaml
volumes:
  - name: config-volume
    emptyDir: {}

initContainers:
  - volumeMounts:
      - name: config-volume
        mountPath: /config  # Init writes here

containers:
  - volumeMounts:
      - name: config-volume
        mountPath: /etc/otel/config  # Main reads here
```

---

## Troubleshooting Phase 2 Failures

### Failure: `image architecture ... not in supported list`

**Diagnosis**:
```bash
# Check image manifest
crane manifest otel/opentelemetry-collector:0.88.0 | jq '.manifests[].platform'

# Output:
# {
#   "architecture": "amd64",
#   "os": "linux"
# }
```

**Fix**:
```yaml
app_params:
  image_architecture_compatibility:
    supported_architectures: ["amd64"]  # Match actual image
```

### Failure: `health probe targets /health which is not in health_endpoints`

**Diagnosis**:
```bash
# Check OTel Collector documentation or logs
kubectl logs deployment/otel-collector | grep -i health

# OTel uses: /healthz, /ready, /metrics (not /health)
```

**Fix**:
```yaml
livenessProbe:
  httpGet:
    path: /healthz     # Use actual endpoint
    port: 13133
```

### Failure: `init containers mount volumes but main containers don't mount them`

**Diagnosis**:
```bash
kubectl describe pod <otel-collector-pod> | grep Mounts -A 10

# Check: do both init and main containers mount same volume?
```

**Fix**:
```yaml
volumes:
  - name: config
    emptyDir: {}

initContainers:
  - volumeMounts:
      - name: config
        mountPath: /config

containers:
  - volumeMounts:
      - name: config        # Same volume name
        mountPath: /config  # Same or parent path
```

---

## Next Steps

After Phase 2 validation passes:
1. **Phase 3 (Deploy)**: Test against real cluster
2. **Phase 4 (Performance)**: Validate startup time, latency
3. **Phase 5 (Observability)**: Verify metrics, logging, tracing

See main [PHASE2.md](./PHASE2.md) for full framework documentation.
