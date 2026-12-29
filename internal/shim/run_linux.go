package shim

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const logTail = 16 << 10

// Run is the step that executes the solution. It returns the exit code of the container.
//
// The exit code of the solution is only written down. It is the grader that decides what it means.
func Run(args []string, log io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(log)
	out := flags.String("out", "/out", "folder for the output of the solution")
	seconds := flags.Int64("seconds", 60, "time limit")
	maxOutput := flags.Int64("max-output", 1_000_000, "limit for standard output and for standard error, in bytes")
	fileSize := flags.Uint64("max-file", 0, "largest file that the solution can write, in bytes")
	if err := flags.Parse(args); err != nil || flags.NArg() == 0 {
		fmt.Fprintln(log, "shim run: wrong arguments")
		return ExitNotStarted
	}
	result, err := execute(flags.Args(), limits{time.Duration(*seconds) * time.Second, *maxOutput, *fileSize})
	if err != nil {
		fmt.Fprintln(log, "shim run: cannot start the command:", err)
		return ExitNotStarted
	}
	logOutput(log, result)
	switch {
	case result.timedOut:
		fmt.Fprintf(log, "shim run: stopped after %d seconds\n", *seconds)
		return ExitTimeLimit
	case result.flooded:
		fmt.Fprintf(log, "shim run: stopped after %d bytes of output\n", *maxOutput)
		return ExitOutputLimit
	}
	if err := saveOutput(*out, result); err != nil {
		fmt.Fprintln(log, "shim run: cannot save the output:", err)
		return ExitNotStarted
	}
	return 0
}

// saveOutput writes the files for the grader. The solution could write to this folder too, so first everything
// in it is removed: a file with a wrong name, a link, or simply so much that nothing else fits.
func saveOutput(folder string, result *execResult) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := removeAll(filepath.Join(folder, entry.Name())); err != nil {
			return err
		}
	}
	summary, err := json.Marshal(RunResult{ExitCode: result.exitCode, DurationMS: result.duration.Milliseconds()})
	if err != nil {
		return err
	}
	return errors.Join(
		create(filepath.Join(folder, "stdout"), result.stdout),
		create(filepath.Join(folder, "stderr"), result.stderr),
		create(filepath.Join(folder, "result.json"), summary),
	)
}

// removeAll also removes folders that were made read-only.
func removeAll(path string) error {
	_ = filepath.WalkDir(path, func(p string, entry os.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

func create(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

func logOutput(log io.Writer, result *execResult) {
	for _, stream := range []struct {
		name string
		data []byte
	}{{"stdout", result.stdout}, {"stderr", result.stderr}} {
		data := stream.data
		if len(data) == 0 {
			continue
		}
		fmt.Fprintf(log, "--- %s, %d bytes", stream.name, len(data))
		if len(data) > logTail {
			data = data[len(data)-logTail:]
			fmt.Fprintf(log, ", the last %d", logTail)
		}
		fmt.Fprintf(log, "\n%s\n", data)
	}
	fmt.Fprintf(log, "--- exit code %d after %d ms\n", result.exitCode, result.duration.Milliseconds())
}
