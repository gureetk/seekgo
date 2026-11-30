// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gureetk/seekgo/internal/measure"
)

// The measuring run of the binary itself (M14): its size, how long it
// takes to start, and its memory before any search. It builds seekgo as
// CI's build job does, without the race detector whatever the test runs
// with, and starts it with the built-in config. The engines' requests go
// to a proxy on a closed local port, as in CI's smoke test, so Mojeek's
// handshake fails at once and nothing leaves the machine.
//
// The run sets no target. Run it with -v to see the figures:
//
//	go test -count=1 -v -run '^TestMeasure$' ./cmd/seekgo

// measureStarts is how many times the binary is started.
const measureStarts = 5

func TestMeasure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the measuring run reads /proc")
	}
	if testing.Short() {
		t.Skip("the measuring run is skipped with -short")
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to build the binary with")
	}
	bin := filepath.Join(t.TempDir(), "seekgo")
	build := exec.Command(goTool, "build", "-trimpath", "-tags", "netgo,osusergo",
		"-ldflags", "-s -w -X main.version=measure", "-o", bin, "./cmd/seekgo")
	// From the module's root: CI's release set is a -modfile in GOFLAGS,
	// which names a file relative to the directory go runs in.
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	fi, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}

	var ready []time.Duration
	var rss, hwm int64
	for i := 0; i < measureStarts; i++ {
		d, r, h := measureStart(t, bin)
		ready = append(ready, d)
		if i == 0 || r > rss {
			rss, hwm = r, h
		}
	}
	slices.Sort(ready)

	var b strings.Builder
	fmt.Fprintf(&b, "the seekgo binary, built as CI builds it (CGO off, -trimpath, -s -w)\n")
	fmt.Fprintf(&b, "%s %s/%s\n\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "size: %d bytes (%s)\n", fi.Size(), measure.MB(fi.Size()))
	fmt.Fprintf(&b, "start to the first answer on /healthz, %d starts: fastest %s, median %s, slowest %s\n",
		len(ready), ms(ready[0]), ms(ready[len(ready)/2]), ms(ready[len(ready)-1]))
	fmt.Fprintf(&b, "one second after the start, before any search: VmRSS %s, VmHWM %s (the largest of the starts)\n",
		measure.MB(rss), measure.MB(hwm))
	t.Log("\n" + b.String())
}

func ms(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond)) }

// closedPort returns a local address that nothing listens on.
func closedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// measureStart starts the binary once. It returns the time from the start
// of the process to the first answer on /healthz, and the process's VmRSS
// and VmHWM a second after that.
func measureStart(t *testing.T, bin string) (ready time.Duration, rss, hwm int64) {
	t.Helper()
	addr := closedPort(t)
	var logs bytes.Buffer
	cmd := exec.Command(bin, "-listen", addr)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{
		"SEEKGO_OUTBOUND_PROXY=http://" + closedPort(t),
		"SEEKGO_IMGPROXY_CACHE_DIR=" + t.TempDir(),
	}
	cmd.Stdout, cmd.Stderr = &logs, &logs
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: time.Second}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	stop := func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(15 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
	}
	for {
		resp, err := client.Get("http://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = time.Since(start)
				break
			}
		}
		select {
		case err := <-exited:
			t.Fatalf("seekgo exited before it answered: %v\n%s", err, logs.String())
		default:
		}
		if time.Since(start) > 30*time.Second {
			stop()
			t.Fatalf("seekgo did not answer on /healthz in 30 s:\n%s", logs.String())
		}
		time.Sleep(500 * time.Microsecond)
	}
	time.Sleep(time.Second)
	rss, hwm, err := measure.ProcStatus(cmd.Process.Pid)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	if l := logs.String(); !strings.Contains(l, "seekgo started") || !strings.Contains(l, "stopped") {
		t.Errorf("the logs lack the start or the stop:\n%s", l)
	}
	return ready, rss, hwm
}
