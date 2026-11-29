package posta

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestExecFixtureProcess(t *testing.T) {
	switch os.Getenv("POSTA_EXEC_FIXTURE") {
	case "lines":
		fmt.Println("one")
		fmt.Println("two")
	case "oversized":
		fmt.Println(strings.Repeat("x", 5<<20))
		fmt.Println("after")
	default:
		return
	}
	os.Exit(0)
}

func TestExecReportsOutputScannerFailure(t *testing.T) {
	run := func(mode string, onLine func(string)) ExecResult {
		return Exec(context.Background(), os.Args[0], []string{"-test.run=^TestExecFixtureProcess$"}, 5*time.Second, append(os.Environ(), "POSTA_EXEC_FIXTURE="+mode), onLine)
	}
	var lines []string
	if r := run("lines", func(line string) { lines = append(lines, line) }); !r.OK || strings.Join(lines, ",") != "one,two" {
		t.Fatalf("normal output: %+v, lines %v", r, lines)
	}
	r := run("oversized", func(string) {})
	if r.OK || !strings.Contains(r.Stderr, "Ошибка чтения вывода") {
		t.Fatalf("oversized output was not reported: OK=%v, code=%d, stderr=%q", r.OK, r.Code, r.Stderr)
	}
}
