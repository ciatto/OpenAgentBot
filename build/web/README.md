# Native release build for AgentBot Web

AgentBot owns this packaging path. Plugável remains an optional infrastructure connection; standalone behavior, provider choice, runtime auth, protocol and release flags do not change.

The existing Dockerfile's browser artifact stage now runs on Linux amd64 or arm64 with Go. It reads integrity hashes and exact versions from the existing dependency lock and extracts only React, ReactDOM, scheduler, their type declarations and the architecture-specific TypeScript compiler. The compiler's executable is Microsoft's native Go binary, called directly. Verified package archives are data inputs; no Bun, Node, npm, package lifecycle hooks or JS CLI wrappers run. Vite configuration and dev sources are unchanged for existing local contributors.

The compiler type-checks the existing TS project. Go esbuild then generates ESM bundles with lazy chunks from the same React entry, linked CSS, the original HTML/discovery files and immutable fingerprints. Go precompresses each eligible file using gzip and Brotli. The current runtime serves both package formats and continues to preserve the OAuth popup's opener policy.

From a clean checkout with an empty web build workspace:

```sh
(cd build/web && go test -mod=readonly ./... && go build -mod=readonly -o /tmp/agentbot-web .)
/tmp/agentbot-web -web web
AGENTBOT_NATIVE_DIST="$PWD/web/dist" AGENTBOT_CHROME=/usr/bin/google-chrome go test -mod=readonly ./cmd/bot -run 'TestNativeWebBrowserSmoke|TestStatic' -count=1 -timeout=140s
```

Use the established AgentBot build and deployment path. Candidate rollout must leave the unified feature disabled until its upstream and live browser acceptance have succeeded. If packaging fails, retain or restore the prior healthy image; do not regenerate it with the legacy toolchain. The new release runs the backend Go test suite, native packaging tests and TypeScript checking. Legacy Bun-specific UI unit tests remain as source; the separate browser smoke exercises the native artifact instead of launching Bun. This does not certify the live OAuth flow.

