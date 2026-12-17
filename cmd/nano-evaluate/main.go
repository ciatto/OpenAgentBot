// Offline tool for the independent evaluator. Never install signing keys on
// the runner, API server or inference consumer.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/ciatto/OpenAgentBot/internal/nanogate"
)

func read(path string, max int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		panic("input unavailable")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		panic("invalid input size")
	}
	return b
}

func main() {
	if len(os.Args) != 6 {
		fmt.Fprintln(os.Stderr, "nano-evaluate MODEL SUITE.json WORKSPACE JOB SEED_FILE (32 raw bytes, or - to only evaluate)")
		os.Exit(2)
	}
	a := os.Args
	b, suite := read(a[1], 350000), read(a[2], 16<<20)
	var seed []byte
	if a[5] != "-" {
		info, err := os.Stat(a[5])
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			panic("private seed file required")
		}
		seed = read(a[5], 32)
	}
	var m nanogate.Manifest
	var err error
	if a[5] == "-" {
		e, evalErr := nanogate.Evaluate(b, suite, a[3], a[4])
		m.Evidence = e
		err = evalErr
	} else {
		m, err = nanogate.Sign(b, suite, a[3], a[4], seed)
	}
	if json.NewEncoder(os.Stdout).Encode(m) != nil {
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(seed) > 0 {
		fmt.Fprintln(os.Stderr, nanogate.Filename(a[3], a[4], m.Evidence.ModelSHA256))
	}
}
