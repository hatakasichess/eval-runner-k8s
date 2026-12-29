package shim

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type limits struct {
	time     time.Duration
	output   int64 // bytes of standard output, and the same again of standard error
	fileSize uint64
}

type execResult struct {
	stdout, stderr []byte
	exitCode       int
	duration       time.Duration
	timedOut       bool
	flooded        bool
}

// execute runs a command until it ends or breaks a limit, and leaves no process behind.
func execute(command []string, limit limits) (*execResult, error) {
	if limit.fileSize > 0 {
		// The command inherits this. It matters for the few files outside of the limited folders, such as
		// /dev/termination-log, which is a file on the disk of the node.
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: limit.fileSize, Max: limit.fileSize}); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	// Pipes made by hand: cmd.Wait would wait for every process that still holds one of them.
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer outRead.Close()
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		outWrite.Close()
		return nil, err
	}
	defer errRead.Close()
	cmd.Stdout, cmd.Stderr = outWrite, errWrite

	started := time.Now()
	err = cmd.Start()
	outWrite.Close()
	errWrite.Close()
	if err != nil {
		return nil, err
	}

	flooded := make(chan struct{})
	var once sync.Once
	var readers sync.WaitGroup
	var stdout, stderr bytes.Buffer
	read := func(from io.Reader, to *bytes.Buffer) {
		defer readers.Done()
		_, _ = io.CopyN(to, from, limit.output)
		// Whatever comes after the limit is read and dropped, so that the command does not hang.
		if n, _ := io.Copy(io.Discard, io.LimitReader(from, 1)); n > 0 {
			once.Do(func() { close(flooded) })
		}
		_, _ = io.Copy(io.Discard, from)
	}
	readers.Add(2)
	go read(outRead, &stdout)
	go read(errRead, &stderr)

	ended := make(chan *os.ProcessState, 1)
	go func() {
		state, _ := cmd.Process.Wait()
		ended <- state
	}()

	result := &execResult{}
	timer := time.NewTimer(limit.time)
	defer timer.Stop()
	var state *os.ProcessState
	select {
	case state = <-ended:
	case <-timer.C:
		result.timedOut = true
	case <-flooded:
		result.flooded = true
	}
	result.duration = time.Since(started)
	killAll(cmd.Process.Pid)
	if state == nil {
		state = <-ended
	}
	readers.Wait()
	select {
	case <-flooded: // it printed too much and ended before anybody looked
		result.flooded = true
	default:
	}
	result.stdout, result.stderr = stdout.Bytes(), stderr.Bytes()
	result.exitCode = exitCode(state)
	return result, nil
}

// killAll ends the command and everything that it started, also what left the process group.
func killAll(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	if os.Getpid() == 1 {
		// In a container the shim is process 1, and -1 means all the others.
		_ = syscall.Kill(-1, syscall.SIGKILL)
	}
}

func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
