// SPDX-License-Identifier: AGPL-3.0-or-later

// Package cacerts embeds a fallback CA bundle for hosts that have none,
// such as a scratch image or a minimal Debian LXC without ca-certificates.
//
// roots.pem in the repo is Mozilla's bundle (from certifi) so local builds
// work. CI overwrites it from the runner's ca-certificates package before
// each release build.
package cacerts

import (
	"crypto/x509"
	_ "embed"
	"errors"
	"sync"
)

//go:embed roots.pem
var rootsPEM []byte

var (
	once        sync.Once
	useFallback bool
	installErr  error
)

// Pool parses the embedded bundle.
func Pool() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rootsPEM) {
		return nil, errors.New("cacerts: embedded bundle holds no certificates")
	}
	return pool, nil
}

// Install registers the embedded bundle with crypto/x509 as the fallback
// roots. Go uses them only when the host has no CA roots of its own. It
// reports whether the fallback is in use, so the caller can log a warning.
// Calls after the first return the first result.
func Install() (usingFallback bool, err error) {
	once.Do(func() {
		pool, err := Pool()
		if err != nil {
			installErr = err
			return
		}
		sys, sysErr := x509.SystemCertPool()
		//lint:ignore SA1019 Subjects is accurate for system pools on Linux, the only target.
		hasSystem := sysErr == nil && len(sys.Subjects()) > 0
		x509.SetFallbackRoots(pool)
		useFallback = !hasSystem
	})
	return useFallback, installErr
}
