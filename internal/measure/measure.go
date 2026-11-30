// SPDX-License-Identifier: AGPL-3.0-or-later

// Package measure holds what Seekgo's measuring runs share: reading a
// process's memory figures, and running a test binary again as a child
// process, so that each run is measured in a process of its own.
//
// Only tests import it. The measuring runs are TestMeasure in
// internal/server (the whole server on the saved pages), in
// internal/imgproxy (the image proxy holding large pictures) and in
// cmd/seekgo (the start-up time and the binary's size).
package measure

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Sample is a process's memory at one moment.
type Sample struct {
	Label string `json:"label"`
	// VmRSS and VmHWM are the resident set and its high-water mark, in
	// bytes, from /proc/<pid>/status.
	VmRSS int64 `json:"vm_rss"`
	VmHWM int64 `json:"vm_hwm"`
	// HeapInuse and HeapAlloc are runtime.MemStats' figures: the bytes
	// in heap spans in use, and the bytes of live and not yet swept
	// objects. Sys is everything Go took from the system.
	HeapInuse  uint64 `json:"heap_inuse"`
	HeapAlloc  uint64 `json:"heap_alloc"`
	StackInuse uint64 `json:"stack_inuse"`
	Sys        uint64 `json:"sys"`
	// GoHeld is what the Go runtime holds of the system's memory: Sys
	// less the heap it has given back.
	GoHeld     uint64 `json:"go_held"`
	NumGC      uint32 `json:"num_gc"`
	Goroutines int    `json:"goroutines"`
}

// Take samples this process.
func Take(label string) Sample {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s := Sample{
		Label:     label,
		HeapInuse: m.HeapInuse, HeapAlloc: m.HeapAlloc, StackInuse: m.StackInuse, Sys: m.Sys,
		GoHeld: m.Sys - m.HeapReleased,
		NumGC:  m.NumGC, Goroutines: runtime.NumGoroutine(),
	}
	s.VmRSS, s.VmHWM, _ = ProcStatus(os.Getpid())
	return s
}

// Settle runs a garbage collection and returns freed memory to the
// system, so that the next sample shows what the process holds on to.
func Settle() { debug.FreeOSMemory() }

// ProcStatus returns the VmRSS and VmHWM of a process, in bytes, from
// /proc/<pid>/status.
func ProcStatus(pid int) (rss, hwm int64, err error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, 0, err
	}
	rss, hwm = statusKB(b, "VmRSS:")*1024, statusKB(b, "VmHWM:")*1024
	if rss == 0 || hwm == 0 {
		return rss, hwm, errors.New("measure: no VmRSS or VmHWM in /proc status")
	}
	return rss, hwm, nil
}

// statusKB returns the value of a "Name:   123 kB" line of a /proc status
// file, or 0.
func statusKB(status []byte, name string) int64 {
	for _, line := range strings.Split(string(status), "\n") {
		rest, ok := strings.CutPrefix(line, name)
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			return 0
		}
		n, _ := strconv.ParseInt(f[0], 10, 64)
		return n
	}
	return 0
}

// MB writes a number of bytes as megabytes with one decimal, such as
// "12.3 MB". A megabyte here is 1024 * 1024 bytes, as in GOMEMLIMIT's MiB.
func MB[N int | int64 | uint64](n N) string {
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
}

// Table lays samples out as text, one line each.
func Table(samples []Sample) string {
	var b strings.Builder
	w := len("moment")
	for _, s := range samples {
		w = max(w, len(s.Label))
	}
	fmt.Fprintf(&b, "%-*s  %9s  %9s  %11s  %10s  %10s  %10s\n", w, "moment", "VmRSS", "VmHWM", "heap in use", "heap alloc", "held by Go", "goroutines")
	for _, s := range samples {
		fmt.Fprintf(&b, "%-*s  %9s  %9s  %11s  %10s  %10s  %10d\n", w, s.Label, MB(s.VmRSS), MB(s.VmHWM), MB(s.HeapInuse), MB(s.HeapAlloc), MB(s.GoHeld), s.Goroutines)
	}
	return b.String()
}

// RunEnv is the environment variable that asks for the measuring runs.
// Without it they are skipped: they build the binary and start child
// processes, which is load that the other packages' tests, run beside
// them, do not need. .github/scripts/measure-run.sh sets it.
const RunEnv = "SEEKGO_MEASURE"

// SkipUnlessAsked skips a measuring run unless RunEnv is set, and where
// there is no /proc to read.
func SkipUnlessAsked(t testing.TB) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the measuring run reads /proc")
	}
	if os.Getenv(RunEnv) == "" {
		t.Skipf("the measuring run is skipped without %s=1: run sh .github/scripts/measure-run.sh", RunEnv)
	}
}

// ChildEnv is the environment variable that tells a test binary it is a
// measuring run's child, and names the run.
const ChildEnv = "SEEKGO_MEASURE_CHILD"

// prefix starts each line the child answers with; the test binary prints
// lines of its own on the same stream.
const prefix = "MEASURE\t"

// Scenario returns the run this process was started for as a child, or ""
// in any other process.
func Scenario() string { return os.Getenv(ChildEnv) }

// Child is a test binary running as a measuring run's child. The parent
// sends it commands, one line each, and the child answers each with one
// line of JSON.
type Child struct {
	Pid int

	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr syncBuffer
	done   chan struct{}
}

// syncBuffer is a buffer that the child's standard error is copied into
// while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// StartChild runs this test binary again, as a process that runs only the
// test called name, with ChildEnv set to scenario and with env besides.
// GOGC and GOMEMLIMIT reach the child only through env. The child is
// stopped when the test ends.
func StartChild(t testing.TB, name, scenario string, env ...string) *Child {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := &Child{done: make(chan struct{})}
	c.cmd = exec.Command(exe, "-test.run=^"+name+"$", "-test.count=1", "-test.timeout=10m")
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GOGC" || k == "GOMEMLIMIT" || k == ChildEnv {
			continue
		}
		c.cmd.Env = append(c.cmd.Env, kv)
	}
	c.cmd.Env = append(append(c.cmd.Env, ChildEnv+"="+scenario), env...)
	c.cmd.Stderr = &c.stderr
	if c.in, err = c.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.out = bufio.NewReaderSize(out, 1<<20)
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c.Pid = c.cmd.Process.Pid
	t.Cleanup(c.Stop)
	return c
}

// Ask sends the child one command and decodes its answer into v, which
// may be nil. It fails the test when the child reports an error, answers
// with something else or goes away.
func (c *Child) Ask(t testing.TB, v any, cmd string, args ...string) {
	t.Helper()
	line := strings.Join(append([]string{cmd}, args...), "\t")
	if strings.Contains(line, "\n") {
		t.Fatalf("measure: command %q holds a line break", line)
	}
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		t.Fatalf("measure: %s: %v\nchild's stderr:\n%s", cmd, err, c.Stderr())
	}
	for {
		got, err := c.out.ReadString('\n')
		if err != nil {
			t.Fatalf("measure: %s: the child went away: %v\nchild's stderr:\n%s", cmd, err, c.Stderr())
		}
		rest, ok := strings.CutPrefix(got, prefix)
		if !ok {
			continue // a line of the test binary's own
		}
		var a answer
		if err := json.Unmarshal([]byte(rest), &a); err != nil {
			t.Fatalf("measure: %s: answer %q: %v", cmd, rest, err)
		}
		if a.Err != "" {
			t.Fatalf("measure: %s: the child says: %s\nchild's stderr:\n%s", cmd, a.Err, c.Stderr())
		}
		if v != nil {
			if err := json.Unmarshal(a.Value, v); err != nil {
				t.Fatalf("measure: %s: value %s: %v", cmd, a.Value, err)
			}
		}
		return
	}
}

// Stderr returns what the child has written to its standard error so far.
func (c *Child) Stderr() string { return c.stderr.String() }

// Stop ends the child: closing its input ends Serve. A child that has not
// gone after 20 seconds is killed.
func (c *Child) Stop() {
	select {
	case <-c.done:
		return
	default:
	}
	close(c.done)
	c.in.Close()
	gone := make(chan struct{})
	go func() { io.Copy(io.Discard, c.out); c.cmd.Wait(); close(gone) }()
	select {
	case <-gone:
	case <-time.After(20 * time.Second):
		c.cmd.Process.Kill()
		<-gone
	}
}

type answer struct {
	Value json.RawMessage `json:"value,omitempty"`
	Err   string          `json:"err,omitempty"`
}

// Serve is the child's side: it reads commands from standard input until
// that closes, and answers each with what handle returns. The commands
// "sample <label>" and "settle" are answered here: a Sample of this
// process, and the same after Settle.
func Serve(handle func(cmd string, args []string) (any, error)) error {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for in.Scan() {
		f := strings.Split(in.Text(), "\t")
		cmd, args := f[0], f[1:]
		var v any
		var err error
		switch cmd {
		case "sample", "settle":
			if cmd == "settle" {
				Settle()
			}
			v = Take(strings.Join(args, " "))
		default:
			v, err = handle(cmd, args)
		}
		var a answer
		if err != nil {
			a.Err = err.Error()
		} else if a.Value, err = json.Marshal(v); err != nil {
			a.Err = err.Error()
		}
		line, err := json.Marshal(a)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(os.Stdout, "%s%s\n", prefix, line); err != nil {
			return err
		}
	}
	return in.Err()
}
