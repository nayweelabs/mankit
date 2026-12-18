package logs_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/redact"
)

// A rotation that cannot open the new file leaves no closed file behind: the next write opens it, and nothing is written to a closed file.
func TestALogFileOpensAgainWhenARotationCouldNot(t *testing.T) {
	defer logs.Rotation(50, 5)()
	path := filepath.Join(t.TempDir(), "x.log")
	f, err := logs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	one, two, three := strings.Repeat("1", 40)+"\n", strings.Repeat("2", 40)+"\n", strings.Repeat("3", 40)+"\n"
	if _, err := f.Write([]byte(one)); err != nil {
		t.Fatal(err)
	}
	// The rotation moves the file along, then cannot open the new one, nor can the write after it.
	logs.FailOpen(t, 2)
	if n, err := f.Write([]byte(two)); err == nil || n != 0 {
		t.Fatalf("a write with no file to go to = %d, %v; want an error and nothing written", n, err)
	}
	if _, err := f.Write([]byte(three)); err != nil {
		t.Fatalf("the next write did not open the file again: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != three {
		t.Errorf("the file holds %q, want the write after the failed rotation", b)
	}
	if b, _ := os.ReadFile(path + ".1"); string(b) != one {
		t.Errorf("%s.1 holds %q, want the file before the rotation", path, b)
	}
}

// With TakeStd, the process's stdout follows the log file across a rotation, so what a detached server prints lands in the current file. It runs in a child process, so the test's own stdout is left alone.
func TestTakeStdFollowsTheFileAcrossARotation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stdout cannot be pointed at a file here")
	}
	path := os.Getenv("NW_MANKIT_TEST_LOGS_TAKESTD_CHILD")
	if path != "" {
		defer logs.Rotation(50, 5)()
		f, err := logs.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.TakeStd(); err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(strings.Repeat("a", 30) + "\n"))
		os.Stdout.WriteString("before\n")
		// What stdout says reaches the file a line at a time, as it is scrubbed, so the rotation waits for it.
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "before\n") {
				break
			}
		}
		// Past the size, so this record rotates the file first.
		f.Write([]byte(strings.Repeat("b", 30) + "\n"))
		os.Stdout.WriteString("after\n")
		f.Close()
		return
	}
	path = filepath.Join(t.TempDir(), "std.log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestTakeStdFollowsTheFileAcrossARotation$")
	cmd.Env = append(os.Environ(), "NW_MANKIT_TEST_LOGS_TAKESTD_CHILD="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the child failed: %v\n%s", err, out)
	}
	now, _ := os.ReadFile(path)
	old, _ := os.ReadFile(path + ".1")
	if !strings.Contains(string(now), "after\n") || strings.Contains(string(now), "before\n") {
		t.Errorf("the file now holds %q, want what stdout said after the rotation", now)
	}
	if !strings.Contains(string(old), "before\n") || strings.Contains(string(old), "after\n") {
		t.Errorf("%s.1 holds %q, want what stdout said before it", path, old)
	}
}

// With TakeStd, what the process writes to stdout and stderr reaches the file without a secret, as a detached server's net/http or a library writes there. It runs in a child process, so the test's own stdout is left alone.
func TestTakeStdWritesNoSecret(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stdout cannot be pointed at a file here")
	}
	token := "tok-invented-std-0090"
	path := os.Getenv("NW_MANKIT_TEST_LOGS_STDSECRET_CHILD")
	if path != "" {
		redact.Keep(token)
		f, err := logs.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.TakeStd(); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(os.Stderr, "http: TLS handshake error with token "+token)
		os.Stdout.WriteString("sent Authorization: Bearer tok-invented-std-0091\nno newline at the end")
		f.Close()
		return
	}
	path = filepath.Join(t.TempDir(), "std.log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestTakeStdWritesNoSecret$")
	cmd.Env = append(os.Environ(), "NW_MANKIT_TEST_LOGS_STDSECRET_CHILD="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the child failed: %v\n%s", err, out)
	}
	got, _ := os.ReadFile(path)
	for _, s := range []string{token, "tok-invented-std-0091"} {
		if strings.Contains(string(got), s) {
			t.Errorf("%s is in the file:\n%s", s, got)
		}
	}
	for _, want := range []string{"http: TLS handshake error with token [redacted]\n", "sent Authorization: [redacted]\n", "no newline at the end"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("the file holds %q, want %q", got, want)
		}
	}
}
