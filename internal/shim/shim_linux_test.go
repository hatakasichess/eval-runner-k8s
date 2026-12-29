package shim

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hatakasichess/eval-runner-k8s/internal/payload"
)

func runStep(t *testing.T, script string, flags ...string) (code int, out string, log string) {
	t.Helper()
	out = t.TempDir()
	var buffer bytes.Buffer
	args := append([]string{"--out", out}, flags...)
	code = Run(append(args, "--", "sh", "-c", script), &buffer)
	return code, out, buffer.String()
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunSeparatesTheStreams(t *testing.T) {
	code, out, log := runStep(t, "echo answer; echo debug >&2; exit 3")
	if code != 0 {
		t.Fatalf("exit code %d: %s", code, log)
	}
	if got := content(t, out+"/stdout"); got != "answer\n" {
		t.Errorf("stdout %q", got)
	}
	if got := content(t, out+"/stderr"); got != "debug\n" {
		t.Errorf("stderr %q", got)
	}
	var result RunResult
	if err := json.Unmarshal([]byte(content(t, out+"/result.json")), &result); err != nil || result.ExitCode != 3 {
		t.Errorf("%+v, %v", result, err)
	}
}

func TestRunTellsTheSignal(t *testing.T) {
	_, out, _ := runStep(t, "kill -SEGV $$")
	if !strings.Contains(content(t, out+"/result.json"), `"exitCode":139`) {
		t.Error(content(t, out+"/result.json"))
	}
}

func TestRunStopsAtTheTimeLimit(t *testing.T) {
	for name, script := range map[string]string{
		"sleeps":               "sleep 30",
		"ignores the signal":   "trap '' TERM INT; sleep 30",
		"child holds the pipe": "sleep 30 & sleep 30",
	} {
		t.Run(name, func(t *testing.T) {
			started := time.Now()
			code, out, log := runStep(t, script, "--seconds", "1")
			if code != ExitTimeLimit {
				t.Errorf("exit code %d: %s", code, log)
			}
			if time.Since(started) > 10*time.Second {
				t.Error("it took too long")
			}
			if _, err := os.Stat(out + "/stdout"); err == nil {
				t.Error("the output of a stopped solution was saved")
			}
		})
	}
}

func TestRunDoesNotWaitForTheBackground(t *testing.T) {
	started := time.Now()
	code, out, _ := runStep(t, "sleep 30 & echo answer")
	if code != 0 || content(t, out+"/stdout") != "answer\n" || time.Since(started) > 10*time.Second {
		t.Errorf("exit code %d after %s", code, time.Since(started))
	}
}

func TestRunLimitsTheOutput(t *testing.T) {
	if code, out, _ := runStep(t, "printf 12345", "--max-output", "5"); code != 0 || content(t, out+"/stdout") != "12345" {
		t.Errorf("exactly the limit: exit code %d", code)
	}
	if code, _, _ := runStep(t, "printf 123456", "--max-output", "5"); code != ExitOutputLimit {
		t.Errorf("one byte more: exit code %d", code)
	}
	if code, _, _ := runStep(t, "yes >&2", "--max-output", "100000"); code != ExitOutputLimit {
		t.Errorf("endless output: exit code %d", code)
	}
}

func TestRunReportsAMissingCommand(t *testing.T) {
	var log bytes.Buffer
	if code := Run([]string{"--out", t.TempDir(), "--", "/no/such/program"}, &log); code != ExitNotStarted {
		t.Errorf("exit code %d", code)
	}
}

func TestRunRemovesWhatTheSolutionLeft(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	script := `cd "$1"; ln -s "$2" stdout; mkdir -p stderr/a; chmod 000 stderr/a; echo '{"exitCode":0}' > result.json; echo x > extra; exit 1`
	var log bytes.Buffer
	if code := Run([]string{"--out", out, "--", "sh", "-c", script, "sh", out, outside}, &log); code != 0 {
		t.Fatalf("exit code %d: %s", code, log.String())
	}
	if content(t, outside) != "untouched" {
		t.Error("the shim followed a link")
	}
	if !strings.Contains(content(t, out+"/result.json"), `"exitCode":1`) {
		t.Error("the solution changed its exit code")
	}
	if entries, _ := os.ReadDir(out); len(entries) != 3 {
		t.Errorf("%d files", len(entries))
	}
}

func gradeStep(t *testing.T, script string, flags ...string) (GradeResult, string) {
	t.Helper()
	dir := t.TempDir()
	var log bytes.Buffer
	args := append([]string{"--report", dir + "/report.json", "--message", dir + "/message"}, flags...)
	if code := Grade(append(args, "--", "sh", "-c", script, "sh", dir), &log); code != 0 {
		t.Fatalf("exit code %d: %s", code, log.String())
	}
	var message GradeResult
	if err := json.Unmarshal([]byte(content(t, dir+"/message")), &message); err != nil {
		t.Fatal(err)
	}
	return message, log.String()
}

func TestGradeHandsOverTheReport(t *testing.T) {
	message, log := gradeStep(t, `echo hello; printf '{"a":1}' > "$1/report.json"`)
	sum := sha256.Sum256([]byte(`{"a":1}`))
	if message.ExitCode != 0 || message.ReportSHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("%+v", message)
	}
	want := ReportMark + base64.StdEncoding.EncodeToString([]byte(`{"a":1}`)) + "\n"
	if !strings.HasSuffix(log, want) || !strings.Contains(log, "hello") {
		t.Errorf("log %q", log)
	}
}

func TestGradeWithoutAReport(t *testing.T) {
	message, log := gradeStep(t, "exit 7")
	if message.ExitCode != 7 || message.ReportSHA256 != "" || strings.Contains(log, ReportMark) {
		t.Errorf("%+v, log %q", message, log)
	}
	if message, _ = gradeStep(t, "sleep 30", "--seconds", "1"); !message.TimedOut {
		t.Errorf("%+v", message)
	}
	if message, _ = gradeStep(t, `ln -s /etc/passwd "$1/report.json"`); message.ReportError == "" || message.ReportSHA256 != "" {
		t.Errorf("a link was taken as a report: %+v", message)
	}
}

func TestWaitUntilClosed(t *testing.T) {
	timeout := errors.New("i/o timeout")
	answers := []error{nil, syscall.ECONNREFUSED, timeout}
	calls := 0
	_, err := waitUntilClosed("x", time.Minute, func(string) error { calls++; return answers[calls-1] })
	if err != nil || calls != 3 {
		t.Errorf("%v after %d calls", err, calls)
	}
	if _, err := waitUntilClosed("x", 0, func(string) error { return nil }); err == nil {
		t.Error("an open network was accepted")
	}
}

func TestUnpackJoinsTheParts(t *testing.T) {
	source, parts, target := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(source+"/a.txt", []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := payload.Pack(map[string]string{"m0": source})
	if err != nil {
		t.Fatal(err)
	}
	half := len(data) / 2
	for name, part := range map[string][]byte{"000": data[:half], "001": data[half:]} {
		if err := os.WriteFile(filepath.Join(parts, name), part, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := unpack(parts, target); err != nil {
		t.Fatal(err)
	}
	if got := content(t, target+"/m0/a.txt"); got != "hello" {
		t.Errorf("%q", got)
	}
}
