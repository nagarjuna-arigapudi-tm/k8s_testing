// Package image provides image-inspection backends. The default backend
// uses google/go-containerregistry ("crane") to pull image metadata
// from a remote registry without needing a Docker daemon.
package image

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/google/go-containerregistry/pkg/crane"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/k8s-testing/ktest/pkg/framework"
)

// CraneInspector implements framework.ImageInspector by talking to the
// configured registry. Anonymous pulls are tried first; in CI you'll
// typically rely on docker config / k8s pull secrets being picked up
// by crane's default keychain (set via the import side effect of
// importing pkg/v1/remote).
type CraneInspector struct {
	// Options are passed through to crane on every call. Use this to
	// inject auth keychains or HTTP transports in tests.
	Options []crane.Option
}

var _ framework.ImageInspector = (*CraneInspector)(nil)

// Inspect fetches the image config and projects it onto framework.ImageInfo.
func (c *CraneInspector) Inspect(ref string) (*framework.ImageInfo, error) {
	if ref == "" {
		return nil, fmt.Errorf("image: empty reference")
	}

	digest, err := crane.Digest(ref, c.Options...)
	if err != nil {
		return nil, fmt.Errorf("image %s: digest: %w", ref, err)
	}
	cfgFile, err := crane.Config(ref, c.Options...)
	if err != nil {
		return nil, fmt.Errorf("image %s: config: %w", ref, err)
	}
	var cf v1.ConfigFile
	if err := jsonUnmarshal(cfgFile, &cf); err != nil {
		return nil, fmt.Errorf("image %s: parse config: %w", ref, err)
	}

	info := &framework.ImageInfo{
		Reference:    ref,
		Digest:       digest,
		Architecture: cf.Architecture,
		OS:           cf.OS,
		User:         cf.Config.User,
		Entrypoint:   cf.Config.Entrypoint,
		Cmd:          cf.Config.Cmd,
		Env:          cf.Config.Env,
		Labels:       cf.Config.Labels,
	}

	// EXPOSE entries look like "8080/tcp"; we only surface the numeric
	// part for TCP since UDP/SCTP exposures are vanishingly rare in
	// practice and tests have to handle them specially anyway.
	for raw := range cf.Config.ExposedPorts {
		port, proto := raw, "tcp"
		if i := strings.Index(raw, "/"); i >= 0 {
			port = raw[:i]
			proto = raw[i+1:]
		}
		if proto != "tcp" {
			continue
		}
		n, err := strconv.Atoi(port)
		if err != nil {
			continue
		}
		info.ExposedPorts = append(info.ExposedPorts, n)
	}

	for vol := range cf.Config.Volumes {
		info.Volumes = append(info.Volumes, vol)
	}

	return info, nil
}
