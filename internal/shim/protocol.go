// Package shim is the small program that runs inside every pod, around the commands of the task.
//
// Kubernetes alone cannot limit the time of one container in a pod, cannot tell standard output from standard
// error, and does not limit how much a container prints. The shim does these three things.
package shim

// Exit codes of the steps "setup" and "run". Kubernetes reports them, so the runner reads them from the API
// and not from a file that the solution could change.
const (
	ExitNetworkOpen = 10  // setup: the pod can still reach the network
	ExitSetup       = 11  // setup: anything else
	ExitTimeLimit   = 124 // run: the solution was stopped after its time
	ExitOutputLimit = 125 // run: the solution printed too much
	ExitNotStarted  = 126 // run: the command of the task cannot be started
)

// ReportMark starts the last line in the log of the grader.
const ReportMark = "@@EVAL-REPORT@@ "

// RunResult is in /out/result.json, next to stdout and stderr. The grader may read it.
type RunResult struct {
	// ExitCode is that of the solution, or 128 plus the number of the signal that ended it.
	ExitCode   int   `json:"exitCode"`
	DurationMS int64 `json:"durationMs"`
}

// GradeResult is the termination message of the grader's container. Kubernetes keeps at most 4096 bytes of it,
// so the report itself is in the log and only its checksum is here.
type GradeResult struct {
	ExitCode     int    `json:"exitCode"`
	TimedOut     bool   `json:"timedOut,omitempty"`
	Flooded      bool   `json:"flooded,omitempty"`
	StartError   string `json:"startError,omitempty"`
	ReportSHA256 string `json:"reportSha256,omitempty"` // empty: there is no report
	ReportError  string `json:"reportError,omitempty"`
}
