// SPDX-License-Identifier: AGPL-3.0-or-later

package measure

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestStatusKB(t *testing.T) {
	status := []byte("Name:\tseekgo\nVmHWM:\t   15360 kB\nVmRSS:\t   14000 kB\nThreads:\t7\n")
	if got := statusKB(status, "VmRSS:"); got != 14000 {
		t.Errorf("VmRSS %d", got)
	}
	if got := statusKB(status, "VmHWM:"); got != 15360 {
		t.Errorf("VmHWM %d", got)
	}
	if got := statusKB(status, "VmSwap:"); got != 0 {
		t.Errorf("a missing line: %d", got)
	}
	if got := statusKB([]byte("VmRSS:\n"), "VmRSS:"); got != 0 {
		t.Errorf("an empty line: %d", got)
	}
}

func TestProcStatusAndTake(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	rss, hwm, err := ProcStatus(os.Getpid())
	if err != nil || rss <= 0 || hwm < rss/2 {
		t.Fatalf("ProcStatus: %d %d %v", rss, hwm, err)
	}
	if _, _, err := ProcStatus(1 << 30); err == nil {
		t.Error("no error for a process that does not exist")
	}
	Settle()
	s := Take("now")
	if s.Label != "now" || s.VmRSS <= 0 || s.VmHWM <= 0 || s.HeapInuse == 0 || s.HeapAlloc == 0 || s.GoHeld == 0 || s.Goroutines < 1 {
		t.Errorf("Take: %+v", s)
	}
}

func TestMBAndTable(t *testing.T) {
	if got := MB(int64(15 << 20)); got != "15.0 MB" {
		t.Errorf("MB: %q", got)
	}
	if got := MB(uint64(1<<20 + 1<<19)); got != "1.5 MB" {
		t.Errorf("MB: %q", got)
	}
	table := Table([]Sample{
		{Label: "started", VmRSS: 15 << 20, VmHWM: 16 << 20, HeapInuse: 3 << 20, HeapAlloc: 2 << 20, GoHeld: 9 << 20, Goroutines: 5},
		{Label: "after 100 searches", VmRSS: 44 << 20, VmHWM: 45 << 20},
	})
	lines := strings.Split(strings.TrimRight(table, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "moment") || !strings.Contains(lines[0], "VmHWM") {
		t.Fatalf("table:\n%s", table)
	}
	for _, want := range []string{"started ", "15.0 MB", "16.0 MB", "3.0 MB", "2.0 MB", "9.0 MB"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("line %q lacks %q", lines[1], want)
		}
	}
	if len(lines[1]) != len(lines[2]) {
		t.Errorf("the lines are not aligned:\n%s", table)
	}
}

// A child answers its own commands, the samples, and reports an error.
func TestChild(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	c := StartChild(t, "TestChildProcess", "echo", "SEEKGO_MEASURE_TEST=from the parent", "GOGC=50")
	if c.Pid <= 0 || c.Pid == os.Getpid() {
		t.Fatalf("child pid %d", c.Pid)
	}
	var got []string
	c.Ask(t, &got, "echo", "one", "two words")
	if len(got) != 4 || got[0] != "one" || got[1] != "two words" || got[2] != "from the parent" || got[3] != "50" {
		t.Errorf("echo: %q", got)
	}
	var s Sample
	c.Ask(t, &s, "sample", "in the child")
	if s.Label != "in the child" || s.VmRSS <= 0 {
		t.Errorf("sample: %+v", s)
	}
	c.Ask(t, &s, "settle", "settled")
	if s.Label != "settled" || s.HeapInuse == 0 {
		t.Errorf("settle: %+v", s)
	}
	c.Ask(t, nil, "echo")
	if rss, _, err := ProcStatus(c.Pid); err != nil || rss <= 0 {
		t.Errorf("the child's status from outside: %d %v", rss, err)
	}
	c.Stop()
	c.Stop() // a second Stop does nothing
	if _, _, err := ProcStatus(c.Pid); err == nil {
		t.Error("the child is still there after Stop")
	}
}

// TestChildProcess is TestChild's child. It does nothing in any other
// process.
func TestChildProcess(t *testing.T) {
	if Scenario() != "echo" {
		t.Skip("run by TestChild, as a child process")
	}
	err := Serve(func(cmd string, args []string) (any, error) {
		if cmd != "echo" {
			return nil, errors.New("unknown command")
		}
		return append(args, os.Getenv("SEEKGO_MEASURE_TEST"), os.Getenv("GOGC")), nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
