#!/bin/bash
# Phase 3: Container Image Inspection Tests (Podman)
#
# This script validates container images using podman (Red Hat Enterprise Linux native)
# It inspects image metadata, layers, and configuration without requiring Kubernetes.
#
# Usage: ./test-image-inspection.sh <image_reference> [test_name]
# Example: ./test-image-inspection.sh otel/opentelemetry-collector:0.88.0
#
# Prerequisites:
#   - podman >= 4.0
#   - jq for JSON parsing
#   - container image available locally or in registry

set -euo pipefail

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# Configuration
IMAGE="${1:-otel/opentelemetry-collector:0.88.0}"
TEST_NAME="${2:-all}"
FAILED_TESTS=0
PASSED_TESTS=0

echo -e "${BLUE}=== Phase 3: Container Image Inspection Tests (Podman) ===${NC}"
echo -e "${BLUE}Image: ${IMAGE}${NC}\n"

# Cleanup function
cleanup() {
    echo -e "\n${BLUE}Cleaning up...${NC}"
    # Remove temporary containers
    podman ps -a --filter "name=test-.*" -q 2>/dev/null | xargs -r podman rm -f 2>/dev/null || true
}

trap cleanup EXIT

# ============================================================================
# Test 1: Image exists and can be pulled
# ============================================================================
test_image_pullable() {
    echo -e "${BLUE}[TEST 1] Image pullable: ${IMAGE}${NC}"

    if podman pull "${IMAGE}" > /dev/null 2>&1; then
        echo -e "${GREEN}✓ PASS${NC}: Image pulled successfully\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: Could not pull image\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Test 2: Image has valid architecture
# ============================================================================
test_image_architecture() {
    echo -e "${BLUE}[TEST 2] Image architecture validation${NC}"

    local arch=$(podman inspect "${IMAGE}" | jq -r '.[0].Architecture')
    echo "  Architecture: ${arch}"

    if [[ "${arch}" =~ ^(amd64|arm64|ppc64le|s390x)$ ]]; then
        echo -e "${GREEN}✓ PASS${NC}: Valid architecture\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: Unsupported architecture: ${arch}\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Test 3: Image has required labels
# ============================================================================
test_image_labels() {
    echo -e "${BLUE}[TEST 3] Image labels validation${NC}"

    local labels=$(podman inspect "${IMAGE}" | jq -r '.[0].Labels // {}')
    local required_labels=("org.opencontainers.image.source" "org.opencontainers.image.version")
    local missing=0

    for label in "${required_labels[@]}"; do
        if echo "${labels}" | jq -e ".\"${label}\"" > /dev/null 2>&1; then
            echo "  ✓ Label present: ${label}"
        else
            echo "  ✗ Label missing: ${label}"
            ((missing++))
        fi
    done

    if [ ${missing} -eq 0 ]; then
        echo -e "${GREEN}✓ PASS${NC}: All required labels present\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${YELLOW}⚠ WARN${NC}: Missing ${missing} label(s)\n"
        ((PASSED_TESTS++))
        return 0
    fi
}

# ============================================================================
# Test 4: Image USER/USER directive
# ============================================================================
test_image_user() {
    echo -e "${BLUE}[TEST 4] Image USER directive${NC}"

    local user=$(podman inspect "${IMAGE}" | jq -r '.[0].Config.User // "root"')
    echo "  User: ${user}"

    if [[ "${user}" != "root" && "${user}" != "" && "${user}" != "0" ]]; then
        echo -e "${GREEN}✓ PASS${NC}: Image runs as non-root (${user})\n"
        ((PASSED_TESTS++))
        return 0
    elif [[ "${user}" == "root" || "${user}" == "0" ]]; then
        echo -e "${YELLOW}⚠ WARN${NC}: Image runs as root\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: Could not determine user\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Test 5: Image exposed ports
# ============================================================================
test_image_exposed_ports() {
    echo -e "${BLUE}[TEST 5] Image exposed ports validation${NC}"

    local exposed=$(podman inspect "${IMAGE}" | jq -r '.[0].Config.ExposedPorts // {}' | jq -r 'keys[]' | head -10)

    if [ -z "${exposed}" ]; then
        echo -e "${YELLOW}⚠ WARN${NC}: No exposed ports declared\n"
        ((PASSED_TESTS++))
        return 0
    fi

    echo "  Exposed ports:"
    echo "${exposed}" | while read -r port; do
        echo "    - ${port}"
    done
    echo -e "${GREEN}✓ PASS${NC}: Ports documented\n"
    ((PASSED_TESTS++))
    return 0
}

# ============================================================================
# Test 6: Image ENTRYPOINT and CMD
# ============================================================================
test_image_entrypoint() {
    echo -e "${BLUE}[TEST 6] Image ENTRYPOINT and CMD${NC}"

    local entrypoint=$(podman inspect "${IMAGE}" | jq -r '.[0].Config.Entrypoint // "null"')
    local cmd=$(podman inspect "${IMAGE}" | jq -r '.[0].Config.Cmd // "null"')

    echo "  Entrypoint: ${entrypoint}"
    echo "  Cmd: ${cmd}"

    if [[ "${entrypoint}" != "null" || "${cmd}" != "null" ]]; then
        echo -e "${GREEN}✓ PASS${NC}: Executable entry point defined\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: No entrypoint or command\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Test 7: Image VOLUME declarations
# ============================================================================
test_image_volumes() {
    echo -e "${BLUE}[TEST 7] Image VOLUME declarations${NC}"

    local volumes=$(podman inspect "${IMAGE}" | jq -r '.[0].Config.Volumes // {}' | jq -r 'keys[]')

    if [ -z "${volumes}" ]; then
        echo -e "${YELLOW}⚠ WARN${NC}: No volumes declared\n"
        ((PASSED_TESTS++))
        return 0
    fi

    echo "  Declared volumes:"
    echo "${volumes}" | while read -r vol; do
        echo "    - ${vol}"
    done
    echo -e "${GREEN}✓ PASS${NC}: Volumes documented\n"
    ((PASSED_TESTS++))
    return 0
}

# ============================================================================
# Test 8: Container can start (basic smoke test)
# ============================================================================
test_container_starts() {
    echo -e "${BLUE}[TEST 8] Container startup (smoke test)${NC}"

    local test_container="test-$(date +%s)"

    if podman run --rm --name "${test_container}" \
        --entrypoint sh \
        "${IMAGE}" \
        -c "echo 'Container started successfully'" > /dev/null 2>&1; then
        echo -e "${GREEN}✓ PASS${NC}: Container can start\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: Container failed to start\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Test 9: Image history (layer inspection)
# ============================================================================
test_image_history() {
    echo -e "${BLUE}[TEST 9] Image layer count validation${NC}"

    local layer_count=$(podman history "${IMAGE}" --quiet | wc -l)
    echo "  Total layers: ${layer_count}"

    if [ ${layer_count} -gt 1 ]; then
        echo -e "${GREEN}✓ PASS${NC}: Image has proper layer structure\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: Minimal or corrupted layer structure\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Test 10: Image size (warning for large images)
# ============================================================================
test_image_size() {
    echo -e "${BLUE}[TEST 10] Image size validation${NC}"

    local size=$(podman inspect "${IMAGE}" | jq -r '.[0].Size')
    local size_mb=$((size / 1024 / 1024))

    echo "  Image size: ${size_mb} MB"

    if [ ${size_mb} -lt 100 ]; then
        echo -e "${GREEN}✓ PASS${NC}: Compact image size\n"
        ((PASSED_TESTS++))
        return 0
    elif [ ${size_mb} -lt 500 ]; then
        echo -e "${YELLOW}⚠ WARN${NC}: Large image (${size_mb}MB)\n"
        ((PASSED_TESTS++))
        return 0
    else
        echo -e "${RED}✗ FAIL${NC}: Very large image (${size_mb}MB)\n"
        ((FAILED_TESTS++))
        return 1
    fi
}

# ============================================================================
# Run tests
# ============================================================================

# Parse which tests to run
case "${TEST_NAME}" in
    all)
        test_image_pullable
        test_image_architecture
        test_image_labels
        test_image_user
        test_image_exposed_ports
        test_image_entrypoint
        test_image_volumes
        test_container_starts
        test_image_history
        test_image_size
        ;;
    pullable)
        test_image_pullable
        ;;
    architecture)
        test_image_architecture
        ;;
    labels)
        test_image_labels
        ;;
    user)
        test_image_user
        ;;
    ports)
        test_image_exposed_ports
        ;;
    entrypoint)
        test_image_entrypoint
        ;;
    volumes)
        test_image_volumes
        ;;
    smoke)
        test_container_starts
        ;;
    history)
        test_image_history
        ;;
    size)
        test_image_size
        ;;
    *)
        echo -e "${RED}Unknown test: ${TEST_NAME}${NC}"
        exit 1
        ;;
esac

# ============================================================================
# Summary
# ============================================================================

echo -e "${BLUE}=== Test Summary ===${NC}"
echo -e "${GREEN}Passed: ${PASSED_TESTS}${NC}"
echo -e "${RED}Failed: ${FAILED_TESTS}${NC}"

if [ ${FAILED_TESTS} -eq 0 ]; then
    echo -e "\n${GREEN}All tests passed!${NC}"
    exit 0
else
    echo -e "\n${RED}Some tests failed!${NC}"
    exit 1
fi
