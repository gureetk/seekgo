// SPDX-License-Identifier: AGPL-3.0-or-later

package cacerts

import (
	"bytes"
	"testing"
)

func TestEmbeddedBundleParses(t *testing.T) {
	if _, err := Pool(); err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(rootsPEM, []byte("-----BEGIN CERTIFICATE-----")); n < 100 {
		t.Errorf("embedded bundle holds %d certificates, want at least 100", n)
	}
}

func TestInstallIsIdempotent(t *testing.T) {
	a, err1 := Install()
	b, err2 := Install()
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if a != b {
		t.Error("second Install gave a different answer")
	}
}
