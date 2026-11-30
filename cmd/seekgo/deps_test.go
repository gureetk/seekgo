// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The seekgo binary must not link the full client mode. No engine uses it
// since Brave web left, and linking it costs about 7 MB of binary and
// 15 MB of memory even when no request goes through it (the plan's Phase
// 11): azuretls-client brings a QUIC stack and gopacket's tables. Only
// fetchfixtures links it, for probing.
//
// An engine that needs the full mode again has to change this test, and
// the memory figures in the README with it.
func TestSeekgoDoesNotLinkTheFullClient(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to list the dependencies with")
	}
	// From the module's root, with CI's build tags: see TestMeasure.
	list := exec.Command(goTool, "list", "-deps", "-tags", "netgo,osusergo", "./cmd/seekgo")
	list.Dir = filepath.Join("..", "..")
	out, err := list.Output()
	if err != nil {
		msg := err.Error()
		if ee, ok := err.(*exec.ExitError); ok {
			msg += "\n" + string(ee.Stderr)
		}
		t.Fatalf("go list -deps: %s", msg)
	}
	deps := strings.Fields(string(out))
	// The list is the real one: it has what seekgo does link.
	for _, want := range []string{
		"github.com/gureetk/seekgo/cmd/seekgo",
		"github.com/gureetk/seekgo/internal/server",
		"github.com/gureetk/seekgo/internal/netx",
		"net/http",
	} {
		if !slices.Contains(deps, want) {
			t.Fatalf("go list -deps ./cmd/seekgo does not list %s; it lists %d packages", want, len(deps))
		}
	}
	for _, dep := range deps {
		switch {
		case dep == "github.com/gureetk/seekgo/internal/netx/full",
			strings.HasPrefix(dep, "github.com/Noooste/"), // azuretls-client, its HTTP, TLS and QUIC forks
			strings.HasPrefix(dep, "github.com/google/gopacket"):
			t.Errorf("cmd/seekgo links %s: the full client mode is back in the binary", dep)
		}
	}
}
