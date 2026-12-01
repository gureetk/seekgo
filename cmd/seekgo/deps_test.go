// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// linkedModules are the modules that the seekgo binary links, besides its
// own module and the standard library. A new dependency then never
// arrives unseen: it fails this test until the list names it, and a
// dependency that the plan does not name needs the director's yes first.
//
// The Chrome-imitating client left the repo in M19, and with it 20 of the
// 25 modules in go.mod. seekgo had not linked it since Brave web left.
var linkedModules = []string{
	"github.com/BurntSushi/toml",
	"github.com/PuerkitoBio/goquery",
	"github.com/andybalholm/cascadia",
	"golang.org/x/net",
	"golang.org/x/text",
}

// TestSeekgoLinksOnlyItsModules lists the modules of every package that
// seekgo links. In CI's release job GOFLAGS names go.release.mod, so the
// release set is checked too.
func TestSeekgoLinksOnlyItsModules(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to list the dependencies with")
	}
	// From the module's root, with CI's build tags: see TestMeasure.
	list := exec.Command(goTool, "list", "-deps", "-tags", "netgo,osusergo",
		"-f", "{{.ImportPath}} {{with .Module}}{{.Path}}{{end}}", "./cmd/seekgo")
	list.Dir = filepath.Join("..", "..")
	out, err := list.Output()
	if err != nil {
		msg := err.Error()
		if ee, ok := err.(*exec.ExitError); ok {
			msg += "\n" + string(ee.Stderr)
		}
		t.Fatalf("go list -deps: %s", msg)
	}
	var pkgs, mods []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pkg, mod, _ := strings.Cut(line, " ")
		pkgs = append(pkgs, pkg)
		if mod != "" && mod != "github.com/gureetk/seekgo" && !slices.Contains(mods, mod) {
			mods = append(mods, mod)
		}
	}
	// The list is the real one: it has what seekgo does link.
	for _, want := range []string{
		"github.com/gureetk/seekgo/cmd/seekgo",
		"github.com/gureetk/seekgo/internal/server",
		"github.com/gureetk/seekgo/internal/netx",
		"github.com/PuerkitoBio/goquery",
		"net/http",
	} {
		if !slices.Contains(pkgs, want) {
			t.Fatalf("go list -deps ./cmd/seekgo does not list %s; it lists %d packages", want, len(pkgs))
		}
	}
	slices.Sort(mods)
	if !slices.Equal(mods, linkedModules) {
		t.Errorf("seekgo links the modules\n\t%s\nwant\n\t%s", strings.Join(mods, "\n\t"), strings.Join(linkedModules, "\n\t"))
	}
}
