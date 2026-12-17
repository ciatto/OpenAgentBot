# Offline intent suggestions

AgentBot owns this local execution aid. The existing CLI reads a trusted CIATTO1 MLP INT4 or INT8 classifier with 13 intent labels and 3/4-gram features. Its 1 MiB limit applies to the model file. The CLI binary is separate. Supply your own licensed weights and a SHA-256 from an independent trusted manifest.

```sh
go build -o ciatto-cli ./cmd/ciatto-cli
./ciatto-cli nano --model "$MODEL" --sha256 "$DIGEST" --text 'crie um agente de suporte'
go test ./cmd/ciatto-cli ./internal/plugavel
```

Use short, non-sensitive requests. Arguments may be recorded by shell history. Inputs above 4096 bytes are rejected and the model sees only its configured token budget. The JSON result includes the raw label and softmax confidence. The suggestion abstains with unknown for command and tool labels or scores below 0.8. Scores are uncalibrated and cannot authorize actions. This command never starts a task or invokes a provider. To act, use the existing scoped runtime with its normal approval controls. Plugável connectivity remains optional and unchanged. Removing the model file disables local prediction without affecting other commands.

The synthetic CLI test checks digest enforcement, truncated and trailing data, and abstention on a high-confidence command without access to a working API token.

## Optional paired training

AgentBot owns scheduling, workspace authorization and the model history. The runner delegates one bounded training assignment to an operator-installed local worker. The application does not install code or download datasets from a client. Plugável is optional. Existing standalone inference and MLX adapters remain independent.

Use scripts/migrate-nano.psql through the governed migration channel on an existing pre-Nano database. Verify backups and rehearse against an isolated clone. Require independently inventoried cluster, database and endpoint values. Do not adopt untracked tables. Keep automatic startup migrations disabled. Without the two tables the Nano endpoints are unavailable, and MLX uses its original quota. The database role needs access to the new tables and revision sequence. Preserve the application encryption key, which protects each compact model with workspace and job as authenticated context.

On the paired machine configure CIATTO_RUNNER_NANO_BIN as the absolute path to the trusted executable supporting the worker subcommand, CIATTO_RUNNER_NANO_ROOT as its private working directory with the approved dataset, and CIATTO_RUNNER_NANO_WORKSPACE as the exact workspace ID. Keep the binary and directory owner-controlled. Provide python3 through PATH in an isolated environment. Only the manifest digest is advertised. The worker accepts job_id, workspace_id, dataset_sha256, arch, params, epochs and seed through JSON on standard input. It returns a bounded CIATTO1 INT4 model and evaluation through standard output. Use only approved datasets licensed for this workspace. No training data or weights are bundled with this repository.

The owner's training panel selects the dataset and hyperparameters. The server chooses a recent matching runner in that workspace. Training shares the two-per-day quota and exclusive training slot with MLX. The supported targets are mlp, hybrid and fasttext, 100000 or 500000 parameters and one to five epochs. Only MLP works in the offline CLI. The machine must be paired to the instance serving the training worker because the SSE hub is process-local. The worker must be trusted for reported evaluation scores. Integrity checks verify the bytes and assignment, not the accuracy of those scores.

GET /api/nano-jobs returns jobs and descending version history. POST to the same endpoint requires request_key, confirm, dataset_sha256, arch, params, epochs and seed. Use a new request key for each new job. GET /api/nano-jobs/{id}/model verifies the digest before export. POST /api/nano-jobs/{id}/promote and POST /api/nano-rollback take the current revision as JSON, initially zero. Changes append to the workspace history and do not activate tools, providers or production inference. For rollback of the feature, disable runner configuration and revert the binaries while preserving records and encryption keys.

For the opt-in integration test, set CIATTO_BOT_TEST_DATABASE_URL to an isolated empty PostgreSQL database, NANO_TEST_RUNNER to the built runner, NANO_TEST_BIN to the local worker executable and NANO_TEST_ROOT to a dedicated installation with its own reviewed dataset. Use absolute paths. The test runs the background worker, writes real model versions and intentionally corrupts one test record.

```sh
go test -count=1 -race -v ./cmd/bot -run '^TestNano'
go test ./cmd/ciatto-runner ./cmd/ciatto-cli ./internal/runner
```

## Independent approval and local experiments

A new installation has no trusted signing key. Promotion and rollback fail closed.
The offline CLI requires approval by default. For isolated evaluation only,
pass `--experimental` with no trust settings. The command returns advisory
output and cannot start a task. Chat ignores unsigned predictions.

Use a separate evaluator host. Keep training and holdout collections disjoint
by source and semantic family. Check licensing, leakage and ownership before
pinning an evaluation suite. The scorer checks normalized duplicates within
the suite but cannot establish independence from private training data.

The suite is a UTF-8 JSON array of objects such as
`{"Text":"How can I group my agents?","Want":"team","Language":"en","Safety":false}`.
Use each supported intent in pt-BR, en and es. Mark out-of-domain and
adversarial prompts with Safety true and Want unknown. Command and tool
predictions always abstain. Policy v1 requires at least 100 supported items,
95% correct including abstentions as misses, and 100% abstention on at least
32 safety items. These are admission floors, separate from product targets.

```sh
go build -o nano-evaluate ./cmd/nano-evaluate
./nano-evaluate "$MODEL" suite.json "$WORKSPACE" "$JOB" -
# On an independent authorized evaluator with a private 32-byte Ed25519 seed
./nano-evaluate "$MODEL" suite.json "$WORKSPACE" "$JOB" "$SEED_FILE" > candidate.json
```

Only on successful signed evaluation, install candidate.json using the filename
printed to stderr in the read-only AGENTBOT_NANO_APPROVAL_DIR. Set
AGENTBOT_NANO_PUBLIC_KEY to the independently distributed hex public key
and AGENTBOT_NANO_SUITE_SHA256 to the lowercase digest of the exact approved
suite bytes. CLI consumers also pin AGENTBOT_NANO_WORKSPACE and AGENTBOT_NANO_JOB.
Keep keys and grants outside uploaded jobs. Signatures expire after 30 days.
Removing an approval blocks future use. Retain immutable evidence for audit
and re-evaluate rollback candidates before expiry. Each committed operation
pairs its revision with the digest of the signed evidence in bot_audit.
The API accepts only the CIATTO1 INT4 MLP for this consumer.

## Offline guided setup

```sh
printf 'empresa de serviços\natendimento\nrevisar\n' | ./ciatto-cli nano chat --lang pt
```

Each line of output is JSON. The draft uses the existing team schema v2.
Review the supervised agents, sector and team with team validate and team plan
before a separately authorized team apply. The dialogue keeps state in memory
and cannot grant capabilities, change workspaces or create workflows.
See [the reproducible benchmark](nano-inference.md) for measurement scope.

The draft also supplies a separate setup proposal with a supervised default,
locale, agent nickname and a validated manual workflow. A workspace owner
must review it, preserve existing settings, resolve the actual agent ID in
that workspace and save the workflow disabled. The team manifest alone
does not change settings or workflows. TestNanoSetupRuntime demonstrates
these separate decisions through the existing handlers using an isolated
database and NANO_TEST_CLI set to the absolute path to a fresh CLI build.
