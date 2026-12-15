package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner/sandbox"
)

// Explicit local-only sandbox command. It is not remotely routable through
// the existing runner job protocol; that step requires a separate security
// review and end-to-end certification of provider tools.
func sandboxCommand(args []string) int {
	if len(args) == 0 || args[0] != "exec" {
		printSandbox(map[string]any{"status": "rejected", "error": "usage: ciatto-runner sandbox exec --repo REPO --image PINNED_DIGEST --timeout 90s -- COMMAND [ARG...]"})
		return 2
	}
	flags := flag.NewFlagSet("sandbox exec", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repository := flags.String("repo", "", "")
	image := flags.String("image", "", "")
	duration := flags.Duration("timeout", 90*time.Second, "")
	if flags.Parse(args[1:]) != nil || strings.TrimSpace(*repository) == "" || strings.TrimSpace(*image) == "" || flags.NArg() == 0 {
		printSandbox(map[string]any{"status": "rejected", "error": "repo, pinned image and command are required"})
		return 2
	}
	result, err := sandbox.Run(context.Background(), sandbox.Config{
		Repository: *repository, Image: *image, Timeout: *duration, Command: flags.Args(),
	})
	if err != nil {
		printSandbox(map[string]any{
			"status": result.Status, "exit_code": result.ExitCode,
			"error": err.Error(), "result": result,
		})
		if result.Status == "timed_out" {
			return 6
		}
		if result.ExitCode > 0 {
			return 5
		}
		return 4
	}
	printSandbox(map[string]any{"status": "succeeded", "result": result})
	return 0
}

func printSandbox(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}
