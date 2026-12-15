package main

import "strings"

func aiRunObservationID(t task, inferenceID string) string {
	// Only the gateway's operation identifier identifies a replay. HTTP trace
	// IDs and prompt cache hits are different operations and must not be deduped.
	if len(inferenceID) > 5 && len(inferenceID) <= 128 && strings.HasPrefix(inferenceID, "airq_") {
		valid := true
		for _, r := range inferenceID[5:] {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				valid = false
				break
			}
		}
		if valid {
			return "airun_" + digest("gateway-inference-v1\x00"+t.Workspace+"\x00"+t.ID+"\x00"+inferenceID)
		}
	}
	// Unknown/cancelled attempts and legacy gateways remain separately visible;
	// absence of a provider operation ID never means the cost was zero.
	return newID("airun")
}
