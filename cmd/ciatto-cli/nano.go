package main

import (
	"encoding/json"
	"flag"
	"github.com/ciatto/OpenAgentBot/internal/nanogate"
	"io"
	"os"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/nano"
)

var labels = nano.Labels()

func loadNano(b []byte, digest string) (*nano.Model, error) {
	return nano.Load(b, digest)
}

func runNano(args []string) (output, int) {
	flags := flag.NewFlagSet("nano", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	experimental := flags.Bool("experimental", false, "unsigned offline experiment")
	path := flags.String("model", "", "")
	digest := flags.String("sha256", "", "")
	text := flags.String("text", "", "")
	fail := func(msg string) (output, int) { return output{Command: "nano", Error: msg}, exitArgs }
	if flags.Parse(args) != nil || flags.NArg() != 0 || len(*digest) != 64 || len(*text) > 4096 || strings.TrimSpace(*text) == "" {
		return fail(usage())
	}
	f, err := os.Open(*path)
	if err != nil {
		return fail("model unavailable")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil {
		return fail("model unavailable")
	}
	m, err := loadNano(b, *digest)
	if err != nil {
		return fail(err.Error())
	}
	status := "advisory"
	if !*experimental || os.Getenv("AGENTBOT_NANO_PUBLIC_KEY") != "" || os.Getenv("AGENTBOT_NANO_SUITE_SHA256") != "" || os.Getenv("AGENTBOT_NANO_APPROVAL_DIR") != "" || os.Getenv("AGENTBOT_NANO_WORKSPACE") != "" || os.Getenv("AGENTBOT_NANO_JOB") != "" {
		if _, err := nanogate.Verify(b, os.Getenv("AGENTBOT_NANO_WORKSPACE"), os.Getenv("AGENTBOT_NANO_JOB")); err != nil {
			return fail(err.Error())
		}
		status = "verified-advisory"
	}
	raw, p := m.Predict(*text)
	intent := nanogate.Suggest(raw, p)
	result, _ := json.Marshal(map[string]any{"label": raw, "confidence": p, "suggestion": intent, "executed": false})
	return output{OK: true, Command: "nano", Status: status, Result: result}, exitOK
}
