package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

const maxSecretConfigBytes = 64 << 10

// secretValue reads one operator-supplied value. An absent value remains unset;
// no credentials are generated, retrieved from a service, or logged here.
func secretValue(key string) (string, error) {
	direct := strings.TrimSpace(os.Getenv(key))
	path := strings.TrimSpace(os.Getenv(key + "_FILE"))
	fail := func(reason string) (string, error) {
		return "", fmt.Errorf("%s: %s", key, reason)
	}
	if direct != "" && path != "" {
		return fail("configure either the environment value or its _FILE, not both")
	}
	if path == "" {
		if len(direct) > maxSecretConfigBytes || strings.ContainsAny(direct, "\x00\r\n") {
			return fail("invalid configuration value")
		}
		return direct, nil
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 {
		return fail("configuration file must be a readable private regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return fail("configuration file could not be opened")
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || after.Mode().Perm()&0077 != 0 || !os.SameFile(before, after) {
		return fail("configuration file identity or permissions changed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSecretConfigBytes+1))
	if err != nil || len(raw) > maxSecretConfigBytes {
		return fail("configuration file is unreadable or exceeds the size limit")
	}
	value := strings.TrimSpace(string(raw))
	if value == "" || strings.ContainsAny(value, "\x00\r\n") {
		return fail("invalid configuration file value")
	}
	return value, nil
}
