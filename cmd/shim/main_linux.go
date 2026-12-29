// The shim runs inside the pods. Users do not call it.
package main

import (
	"fmt"
	"os"

	"github.com/hatakasichess/eval-runner-k8s/internal/shim"
)

func main() {
	if err := shim.Protect(); err != nil {
		fmt.Fprintln(os.Stderr, "shim:", err)
		os.Exit(1)
	}
	steps := map[string]func([]string) int{
		"setup": func(args []string) int { return shim.Setup(args, os.Stdout) },
		"run":   func(args []string) int { return shim.Run(args, os.Stdout) },
		"grade": func(args []string) int { return shim.Grade(args, os.Stdout) },
	}
	if len(os.Args) > 1 {
		if step, found := steps[os.Args[1]]; found {
			os.Exit(step(os.Args[2:]))
		}
	}
	fmt.Fprintln(os.Stderr, "usage: shim setup|run|grade ...")
	os.Exit(1)
}
