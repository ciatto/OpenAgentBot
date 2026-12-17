# Offline intent suggestions

AgentBot owns this local execution aid. The existing CLI reads a trusted CIATTO1 MLP INT4 classifier with 13 Portuguese intent labels and 3/4-gram features. Its 1 MiB limit applies to the model file. The CLI binary is separate. Supply your own licensed weights and a SHA-256 from an independent trusted manifest.

```sh
go build -o ciatto-cli ./cmd/ciatto-cli
./ciatto-cli nano --model "$MODEL" --sha256 "$DIGEST" --text 'crie um agente de suporte'
go test ./cmd/ciatto-cli ./internal/plugavel
```

Use short, non-sensitive requests. Arguments may be recorded by shell history. Inputs above 4096 bytes are rejected and the model sees only its configured token budget. The JSON result includes the raw label and softmax confidence. The suggestion abstains with unknown for command and tool labels or scores below 0.8. Scores are uncalibrated and cannot authorize actions. This command never starts a task or invokes a provider. To act, use the existing scoped runtime with its normal approval controls. Plugável connectivity remains optional and unchanged. Removing the model file disables local prediction without affecting other commands.

The synthetic CLI test checks digest enforcement, truncated and trailing data, and abstention on a high-confidence command without access to a working API token.
