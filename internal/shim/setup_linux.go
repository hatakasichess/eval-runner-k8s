package shim

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/hatakasichess/eval-runner-k8s/internal/payload"
)

// Setup prepares the pod: it makes sure that the network is closed, unpacks the files of the two steps into
// different volumes, and puts the shim where the other containers find it.
//
// The network comes first. A NetworkPolicy does nothing if the network plugin of the cluster ignores it, and
// some plugins need a moment before a new pod is covered. The solution must not start before that.
func Setup(args []string, log io.Writer) int {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(log)
	parts := flags.String("parts", "/payload", "folder with the parts of the archives")
	run := flags.String("run", "/run-files", "folder for the files of the solution's step")
	grade := flags.String("grade", "/grade-files", "folder for the files of the grader's step")
	bin := flags.String("bin", "/evr", "folder for the shim")
	wait := flags.Duration("network-wait", 20*time.Second, "how long to wait until the network is closed")
	if err := flags.Parse(args); err != nil {
		return ExitSetup
	}

	target := net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))
	waited, err := waitUntilClosed(target, *wait, dial)
	if err != nil {
		fmt.Fprintln(log, "shim setup:", err)
		return ExitNetworkOpen
	}
	fmt.Fprintf(log, "shim setup: no way to %s, checked for %d ms\n", target, waited.Milliseconds())

	err = errors.Join(
		unpack(filepath.Join(*parts, "run"), *run),
		unpack(filepath.Join(*parts, "grade"), *grade),
		copySelf(filepath.Join(*bin, "shim")),
	)
	if err != nil {
		fmt.Fprintln(log, "shim setup:", err)
		return ExitSetup
	}
	return 0
}

const dialTimeout = time.Second

func dial(target string) error {
	connection, err := net.DialTimeout("tcp", target, dialTimeout)
	if err == nil {
		connection.Close()
	}
	return err
}

// waitUntilClosed tries the API server, the one address that exists in every cluster. A refused connection
// counts as open: the packet came back from somewhere.
func waitUntilClosed(target string, limit time.Duration, dial func(string) error) (time.Duration, error) {
	started := time.Now()
	for {
		err := dial(target)
		if err != nil && !errors.Is(err, syscall.ECONNREFUSED) {
			return time.Since(started), nil
		}
		if time.Since(started) > limit {
			return time.Since(started), fmt.Errorf("%s can still be reached after %s: does the cluster enforce the NetworkPolicy?", target, limit)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func unpack(parts, target string) error {
	names, err := filepath.Glob(filepath.Join(parts, "*"))
	if err != nil {
		return err
	}
	sort.Strings(names)
	var readers []io.Reader
	for _, name := range names {
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		readers = append(readers, file)
	}
	return payload.Unpack(io.MultiReader(readers...), target)
}

func copySelf(target string) error {
	source, err := os.Open("/proc/self/exe")
	if err != nil {
		return err
	}
	defer source.Close()
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, source)
	return errors.Join(err, file.Close())
}
