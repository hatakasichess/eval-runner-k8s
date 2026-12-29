package shim

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/hatakasichess/eval-runner-k8s/internal/report"
)

const (
	graderOutput   = 1 << 20
	maxErrorLength = 200 // characters of an error, so that the message stays below the limit of Kubernetes
)

// Grade runs the grader and hands its report over: the report through the log, its checksum through the
// termination message. A log that was cut off or changed does not fit the checksum.
func Grade(args []string, log io.Writer) int {
	flags := flag.NewFlagSet("grade", flag.ContinueOnError)
	flags.SetOutput(log)
	seconds := flags.Int64("seconds", 60, "time limit")
	reportFile := flags.String("report", "/report/report.json", "where the grader writes its report")
	messageFile := flags.String("message", "/dev/termination-log", "termination message of the container")
	if err := flags.Parse(args); err != nil || flags.NArg() == 0 {
		fmt.Fprintln(log, "shim grade: wrong arguments")
		return 1
	}

	var message GradeResult
	var data []byte
	result, err := execute(flags.Args(), limits{time: time.Duration(*seconds) * time.Second, output: graderOutput})
	if err != nil {
		message.ExitCode = ExitNotStarted
		message.StartError = report.Clean(err.Error(), maxErrorLength)
	} else {
		logOutput(log, result)
		message.ExitCode, message.TimedOut, message.Flooded = result.exitCode, result.timedOut, result.flooded
		data, err = readReport(*reportFile)
		if err != nil {
			message.ReportError = report.Clean(err.Error(), maxErrorLength)
		} else if data != nil {
			sum := sha256.Sum256(data)
			message.ReportSHA256 = hex.EncodeToString(sum[:])
		}
	}

	if data != nil {
		fmt.Fprintf(log, "\n%s%s\n", ReportMark, base64.StdEncoding.EncodeToString(data))
	}
	text, err := json.Marshal(message)
	if err == nil {
		err = os.WriteFile(*messageFile, text, 0o644)
	}
	if err != nil {
		fmt.Fprintln(log, "shim grade: cannot write the termination message:", err)
		return 1
	}
	return 0
}

// readReport returns nil if there is no report.
func readReport(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the report is not a regular file")
	}
	if info.Size() > report.MaxBytes {
		return nil, fmt.Errorf("the report has more than %d bytes", report.MaxBytes)
	}
	return os.ReadFile(path)
}
