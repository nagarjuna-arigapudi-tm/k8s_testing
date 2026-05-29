# Phase 3: RHEL Environment Setup Guide

Complete setup guide for Red Hat Enterprise Linux (RHEL) for Phase 3 testing with podman, docker, KUTTL, and Chainsaw.

## Table of Contents

1. [Prerequisites](#prerequisites)
2. [Podman Setup (Recommended for RHEL)](#podman-setup-recommended-for-rhel)
3. [Docker Setup (Alternative)](#docker-setup-alternative)
4. [KUTTL Framework Setup](#kuttl-framework-setup)
5. [Chainsaw Framework Setup](#chainsaw-framework-setup)
6. [Go Testing Framework](#go-testing-framework)
7. [Kubernetes Cluster Setup](#kubernetes-cluster-setup)
8. [Running Phase 3 Tests](#running-phase-3-tests)
9. [Troubleshooting](#troubleshooting)

---

## Prerequisites

### System Requirements

- RHEL 8.x or 9.x
- 4+ CPU cores
- 8GB+ RAM
- 20GB+ disk space
- Sudo/root access for installation

### Verify RHEL Version

```bash
cat /etc/redhat-release
# Output: Red Hat Enterprise Linux release 9.x (Plow)
```

---

## Podman Setup (Recommended for RHEL)

Podman is the native RHEL container runtime and is recommended over Docker.

### Step 1: Install Podman

```bash
# Update system packages
sudo dnf update -y

# Install podman
sudo dnf install -y podman

# Verify installation
podman version

# Expected output:
# Client: Podman Engine
# Version:       4.4.x
# API Version:   4.4.x
```

### Step 2: Configure Podman for Rootless Containers (Optional)

```bash
# Configure user namespaces
echo "user.max_user_namespaces=28633" | sudo tee -a /etc/sysctl.conf
sudo sysctl -p

# Add user to podman group (optional)
sudo usermod -aG podman $(whoami)

# Apply group changes
newgrp podman

# Verify rootless podman works
podman run --rm hello-world
```

### Step 3: Configure Podman Socket (For Remote Access)

```bash
# Enable podman socket for remote connections (optional)
systemctl --user enable podman.socket
systemctl --user start podman.socket

# Set PODMAN_HOST environment variable
export PODMAN_HOST=unix:///run/user/$(id -u)/podman/podman.sock
```

### Step 4: Install podman-compose (Optional)

```bash
# Install podman-compose for docker-compose compatibility
sudo dnf install -y podman-compose

# Or install via Python pip
sudo dnf install -y python3-pip
pip3 install --user podman-compose

# Add to PATH if necessary
export PATH=$PATH:~/.local/bin
```

### Step 5: Configure Container Registries

```bash
# Edit /etc/containers/registries.conf
sudo nano /etc/containers/registries.conf

# Add trusted registries:
[[registry]]
location = "docker.io"
insecure = false

[[registry]]
location = "quay.io"
insecure = false

[[registry]]
location = "ghcr.io"
insecure = false
```

---

## Docker Setup (Alternative)

### Step 1: Enable Docker Repository

```bash
# Install repository tools
sudo dnf install -y dnf-plugins-core

# Add Docker repository
sudo dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo

# Alternatively, use EPEL
sudo dnf install -y https://dl.fedoraproject.org/pub/epel/epel-release-latest-$(rpm -E %rhel).noarch.rpm
```

### Step 2: Install Docker

```bash
# Install docker
sudo dnf install -y docker-ce docker-ce-cli containerd.io

# Start and enable Docker
sudo systemctl start docker
sudo systemctl enable docker

# Verify installation
docker --version
docker run hello-world
```

### Step 3: Configure Docker for Current User (Optional)

```bash
# Add user to docker group
sudo usermod -aG docker $(whoami)

# Apply group changes
newgrp docker

# Verify
docker run hello-world
```

### Step 4: Configure Docker Daemon

```bash
# Create/edit Docker daemon config
sudo nano /etc/docker/daemon.json

# Add configuration:
{
  "storage-driver": "overlay2",
  "live-restore": true,
  "log-driver": "json-file",
  "log-opts": {
    "max-size": "10m",
    "max-file": "3"
  },
  "registry-mirrors": [
    "https://mirror.gcr.io"
  ]
}

# Reload and restart
sudo systemctl daemon-reload
sudo systemctl restart docker
```

---

## KUTTL Framework Setup

KUTTL (Kubernetes Test Utils) is for declarative Kubernetes testing.

### Step 1: Install KUTTL CLI

```bash
# Download latest release
KUTTL_VERSION=$(curl -s https://api.github.com/repos/kudobuilder/kuttl/releases/latest | grep -oP '"tag_name": "\K[^"]+')

# Download binary
wget https://github.com/kudobuilder/kuttl/releases/download/${KUTTL_VERSION}/kubectl-kuttl-${KUTTL_VERSION}-linux-x86_64

# Make executable and install
chmod +x kubectl-kuttl-*
sudo mv kubectl-kuttl-* /usr/local/bin/kubectl-kuttl

# Verify
kubectl-kuttl version
```

### Step 2: Install as kubectl Plugin

```bash
# KUTTL works as kubectl plugin
kubectl kuttl --help

# Or use standalone
kubectl-kuttl test --help
```

### Step 3: Create KUTTL Test Configuration

```bash
# Create tests directory
mkdir -p tests/kuttl

# Create kuttl-test.yaml in root
cat > kuttl-test.yaml <<EOF
apiVersion: kuttl.dev/v1beta1
kind: TestSuite
metadata:
  name: otel-collector-tests
testDirs:
  - tests/kuttl
timeout: 300
kindNodeCache: false
EOF
```

### Step 4: Run KUTTL Tests

```bash
# Run all KUTTL tests
kubectl kuttl test

# Run specific test
kubectl kuttl test --test otel-collector-probe-validation

# Verbose output
kubectl kuttl test -v 5

# Cleanup after tests
kubectl kuttl test --config kuttl-test.yaml --start-kind-cluster false
```

---

## Chainsaw Framework Setup

Chainsaw is a modern declarative E2E testing framework from Kyverno.

### Step 1: Install Chainsaw

```bash
# Download latest release
CHAINSAW_VERSION=$(curl -s https://api.github.com/repos/kyverno/chainsaw/releases/latest | grep -oP '"tag_name": "\K[^"]+')

# Download binary
wget https://github.com/kyverno/chainsaw/releases/download/${CHAINSAW_VERSION}/chainsaw-linux-amd64

# Make executable and install
chmod +x chainsaw-linux-amd64
sudo mv chainsaw-linux-amd64 /usr/local/bin/chainsaw

# Verify
chainsaw version
```

### Step 2: Create Chainsaw Configuration

```bash
# Create .chainsaw.yaml in root
cat > .chainsaw.yaml <<EOF
apiVersion: chainsaw.kyverno.io/v1alpha1
kind: Configuration
metadata:
  name: default
spec:
  timeouts:
    apply: 30s
    assert: 30s
    cleanup: 30s
  testFiles:
    - tests/chainsaw/**/*.yaml
EOF
```

### Step 3: Run Chainsaw Tests

```bash
# Run all chainsaw tests
chainsaw test

# Run specific test
chainsaw test tests/chainsaw/otel-collector-deployment-test.yaml

# Verbose output
chainsaw test -v 5

# Generate report
chainsaw test --report json

# Parallel execution
chainsaw test --parallel 4
```

---

## Go Testing Framework

### Step 1: Install Go (if not installed)

```bash
# Download Go 1.21+
wget https://go.dev/dl/go1.21.5.linux-amd64.tar.gz

# Extract and install
sudo tar -C /usr/local -xzf go1.21.5.linux-amd64.tar.gz

# Add to PATH
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
source ~/.bashrc

# Verify
go version
```

### Step 2: Build ktest

```bash
# Clone repository
git clone https://github.com/yourusername/k8s_work.git
cd k8s_work/testing

# Build binary
make build

# Verify
./bin/ktest -list-tests | head -20
```

### Step 3: Run Go Tests

```bash
# Run all tests
./bin/ktest -config configs/examples/otel-collector-phase2.yaml

# Run specific test
./bin/ktest -config configs/examples/otel-collector-phase2.yaml -run image_architecture_compatibility

# Show test plan without running
./bin/ktest -config configs/examples/otel-collector-phase2.yaml -list
```

---

## Kubernetes Cluster Setup

### Option 1: Kind (Kubernetes in Docker/Podman)

```bash
# Install Kind
GO111MODULE=on go install sigs.k8s.io/kind@latest

# Create cluster
kind create cluster --name test-cluster

# Verify
kubectl cluster-info
kubectl get nodes
```

### Option 2: Minikube

```bash
# Install Minikube
curl -LO https://github.com/kubernetes/minikube/releases/latest/download/minikube-latest.rpm
sudo rpm -ivh minikube-latest.rpm

# Start cluster with podman driver
minikube start --driver=podman --container-runtime=cri-o

# Verify
kubectl cluster-info
```

### Option 3: Local OpenShift (OKD)

For RHEL-native experience, use OpenShift Local (CodeReady Containers).

```bash
# Download from https://developers.redhat.com/products/openshift/download

# Extract and install
crc setup
crc start

# Configure kubeconfig
eval $(crc oc-env)

# Verify
oc cluster-info
oc get nodes
```

---

## Running Phase 3 Tests

### Complete Test Workflow

```bash
# Step 1: Verify environment
podman version
chainsaw version
kubectl-kuttl version
go version

# Step 2: Run container image tests (podman)
cd tests/container-podman
chmod +x test-image-inspection.sh
./test-image-inspection.sh otel/opentelemetry-collector:0.88.0

# Step 3: Start Kubernetes cluster
kind create cluster --name phase3-test

# Step 4: Run Go deployment tests
cd pkg/tests/common/deploy
go test -v -run TestDeployment

# Step 5: Run KUTTL tests
kubectl kuttl test --config kuttl-test.yaml

# Step 6: Run Chainsaw tests
chainsaw test tests/chainsaw/

# Step 7: Cleanup
kind delete cluster --name phase3-test
```

---

## Environment Variables

```bash
# Podman configuration
export PODMAN_HOST=unix:///run/user/$(id -u)/podman/podman.sock

# Kubernetes
export KUBECONFIG=~/.kube/config

# Go testing
export GO111MODULE=on
export GOFLAGS="-mod=mod"

# Container registry
export CONTAINER_REGISTRY=quay.io
export IMAGE_PULL_SECRET=my-registry-secret
```

---

## Troubleshooting

### Podman Issues

**Issue**: "permission denied" running rootless containers

```bash
Solution: Configure user namespaces
echo "$(whoami):100000:65536" | sudo tee -a /etc/subuid /etc/subgid
```

**Issue**: Podman can't pull images

```bash
# Check registry configuration
podman info

# Clear cached credentials
podman logout -a

# Login to registry
podman login quay.io
```

### Docker Issues

**Issue**: "permission denied while trying to connect to Docker daemon"

```bash
Solution: Add user to docker group
sudo usermod -aG docker $(whoami)
newgrp docker
```

**Issue**: "Cannot connect to docker daemon"

```bash
# Restart docker
sudo systemctl restart docker

# Check status
sudo systemctl status docker
```

### KUTTL Issues

**Issue**: "test pod failed"

```bash
# Check pod logs
kubectl logs -n kuttl-test <pod-name>

# Inspect events
kubectl describe pod -n kuttl-test <pod-name>
```

### Chainsaw Issues

**Issue**: "timeout waiting for condition"

```bash
# Increase timeout in .chainsaw.yaml
timeouts:
  assert: 60s  # Increase from 30s
```

### Kubernetes Cluster Issues

**Issue**: "Unable to connect to cluster"

```bash
# Check kubeconfig
kubectl config view

# Reset cluster
kind delete cluster --name test-cluster
kind create cluster --name test-cluster
```

---

## Verification Checklist

- [ ] Podman installed and working (`podman --version`)
- [ ] Docker installed (optional) (`docker --version`)
- [ ] kubectl installed (`kubectl version`)
- [ ] KUTTL installed (`kubectl-kuttl version`)
- [ ] Chainsaw installed (`chainsaw version`)
- [ ] Go 1.21+ installed (`go version`)
- [ ] Kubernetes cluster running (`kubectl cluster-info`)
- [ ] Container image tests working
- [ ] Can deploy to cluster (`kubectl apply -f deployment.yaml`)
- [ ] Network policies working (if applicable)

---

## Next Steps

1. Run Phase 3 container tests (podman/docker)
2. Deploy test suite to Kubernetes cluster
3. Run KUTTL tests for declarative validation
4. Run Chainsaw tests for E2E workflows
5. Analyze results and iterate

See [PHASE3.md](./PHASE3.md) for detailed Phase 3 documentation.
