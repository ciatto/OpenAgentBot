# CIATTO1 offline inference measurements

AgentBot owns this standalone, advisory execution component. It retains the existing CIATTO1 MLP contract and adds INT8 decoding. Callers must authenticate the expected digest and apply policy separately. The single-entry cache is optional, scoped by its caller and never grants authorization. A cached model contains no request memory. No provider or accelerator is required.

## Laboratory comparison

Linux amd64, AMD EPYC 9V74, shared two-CPU quota, Go 1.27.5, GOMAXPROCS=1. Compare OpenAgentBot b839fc0 with only the inference and CLI adapter changes. Model from ciatto-lab 2fdb95f, 51,323 bytes, SHA-256 `cab09d93e836f15aee3d902ee996f05ae34728cea68fbc8d28500a8dfea79ed0`. Test and challenge rows in file order, SHA-256 `ef33c8c57aabcef6e4e48d9dd74835077f3407688774c5b19a4fef3426f862cf`. All 162 top labels and confidence values matched exactly, output SHA-256 `dbb8711d2f59de6dabd9439a02dc9a4a014a93a8098bf19c4e0aaa1680a3d1a1`. This measures parity on existing examples. It provides no independent quality certification.

| Metric | Expanded INT4 | Packed INT4 |
|---|---:|---:|
| Retained heap per instance in bytes | 805,809 | 57,526 |
| Cold p50 / p95 / p99 in µs | 296.519 / 638.387 / 5,767.737 | 52.329 / 184.780 / 7,124.710 |
| Warm p50 / p95 / p99 in µs | 9.414 / 15.964 / 60.111 | 3.516 / 5.909 / 17.446 |
| Cold / warm calls per second | 1,694 / 26,741 | 2,741 / 72,496 |
| Cold / warm bytes allocated per call | 810,346 / 963 | 60,534 / 0 |
| Cold / warm allocations per call | 49.996 / 9.489 | 36.090 / 0 |
| Cold / warm user CPU in µs per call | 321.028 / 11.000 | 60.742 / 4.216 |
| Peak process RSS through warm loop in KiB | 15,116 | 13,624 |
| Inference-only CLI build in bytes | 10,771,969 | 10,771,001 |

Each cell is the median across three fresh processes. Cold means SHA verification, parse, load and prediction from memory. Warm reuses one model. Disk I/O, process startup, manifest verification and chat are outside the timed loops. RSS includes the Go test process. Cold p99 rose in this shared environment. The baseline p99 ranged from 1.29 to 35.20 ms and the candidate ranged from 4.29 to 10.22 ms. Tail performance needs repeat measurement on an isolated host.

An exploratory INT8 sign extension of the same quantized codes with unchanged scales retained 111,669 bytes and matched all outputs. Warm p50 was 2.954 µs in one run. This isolates decoder cost and does not measure INT8 retraining quality. An experimental FP32 lookup and accumulation variant retained 57,157 bytes, with warm p50 3.455 µs, identical labels and maximum confidence drift 3.72e-7. The shipped implementation retains FP64 sums for exact parity. No SIMD, Rust or ONNX speedup is claimed. Linux arm64, Darwin arm64 and Windows amd64 were cross-compiled only.

## Reproduction

Use a checkout with the baseline commit available. Set LAB to the absolute path to the pinned ciatto-lab checkout. Run the following on Linux from the OpenAgentBot root. The candidate overlay wraps the new package with the original CLI contract so changes to promotion or chat do not affect the comparison.

```sh
set -eu
tmp=$(mktemp -d)
mkdir "$tmp/base" "$tmp/packed"
git archive b839fc0 go.mod go.sum cmd/ciatto-cli | tar -x -C "$tmp/base"
cp -R "$tmp/base/." "$tmp/packed/"
mkdir -p "$tmp/packed/internal/nano"
cp internal/nano/model.go "$tmp/packed/internal/nano/"
python3 "$LAB/ailab/dataset.py" --out "$tmp/data"
cat "$tmp/data/test.jsonl" "$tmp/data/challenge.jsonl" >"$tmp/rows"
base64 -d <"$LAB/ailab/evidence/v0.2/int4.nano.gz.b64" | gzip -dc >"$tmp/model"
export NANO_MODEL="$tmp/model" NANO_ROWS="$tmp/rows" GOMAXPROCS=1
sha256sum "$NANO_MODEL" "$NANO_ROWS"
go test -race ./internal/nano
NANO_BENCH_MODEL="$NANO_MODEL" go test ./internal/nano -bench=. -benchmem
cat >"$tmp/packed/cmd/ciatto-cli/nano.go" <<'ADAPTER'
package main

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/nano"
)

var labels = nano.Labels()

func loadNano(b []byte, digest string) (*nano.Model, error) {
	return nano.Load(b, digest)
}

ADAPTER
sed -n '/^func runNano(/,$p' "$tmp/base/cmd/ciatto-cli/nano.go" | sed 's/m\.predict(/m.Predict(/g' >>"$tmp/packed/cmd/ciatto-cli/nano.go"
cat >"$tmp/base/cmd/ciatto-cli/probe_test.go" <<'PROBE'
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestNanoReceipt(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("NANO_MODEL"))
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	data, err := os.Open(os.Getenv("NANO_ROWS"))
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()
	var rows []string
	scan := bufio.NewScanner(data)
	for scan.Scan() {
		var row struct{ Text string }
		if err := json.Unmarshal(scan.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row.Text)
	}
	if scan.Err() != nil || len(rows) != 162 {
		t.Fatal("unexpected rows")
	}
	m, err := loadNano(raw, digest)
	if err != nil {
		t.Fatal(err)
	}
	out := sha256.New()
	for _, q := range rows {
		l, p := m.predict(q)
		fmt.Fprintf(out, "%s %.17g\n", l, p)
	}
	fmt.Printf("model=%s outputs=%x\n", digest, out.Sum(nil))
	var a, z runtime.MemStats
	for _, cold := range []bool{true, false} {
		n := 100000
		if cold {
			n = 500
		}
		times := make([]int64, n)
		runtime.GC()
		runtime.ReadMemStats(&a)
		var before, after syscall.Rusage
		syscall.Getrusage(syscall.RUSAGE_SELF, &before)
		start := time.Now()
		for i := range n {
			now := time.Now()
			if cold {
				m, err = loadNano(raw, digest)
				if err != nil {
					t.Fatal(err)
				}
			}
			m.predict(rows[i%len(rows)])
			times[i] = time.Since(now).Nanoseconds()
		}
		dur := time.Since(start)
		syscall.Getrusage(syscall.RUSAGE_SELF, &after)
		runtime.ReadMemStats(&z)
		slices.Sort(times)
		fmt.Printf("cold=%t n=%d p50=%d p95=%d p99=%d calls/s=%.0f bytes/op=%d allocs/op=%.3f peakKiB=%d userCPU_ns/op=%.0f\n", cold, n, times[n/2], times[n*95/100], times[n*99/100], float64(n)/dur.Seconds(), (z.TotalAlloc-a.TotalAlloc)/uint64(n), float64(z.Mallocs-a.Mallocs)/float64(n), after.Maxrss, float64(after.Utime.Nano()-before.Utime.Nano())/float64(n))
	}
	kept := make([]any, 64)
	runtime.GC()
	runtime.ReadMemStats(&a)
	for i := range kept {
		kept[i], err = loadNano(raw, digest)
		if err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&z)
	runtime.KeepAlive(kept)
	fmt.Printf("retained/model=%d\n", (int64(z.HeapAlloc)-int64(a.HeapAlloc))/64)
}
PROBE
sed 's/m\.predict(/m.Predict(/g' "$tmp/base/cmd/ciatto-cli/probe_test.go" >"$tmp/packed/cmd/ciatto-cli/probe_test.go"
for p in base packed
do
  (cd "$tmp/$p" && go build -trimpath -o cli ./cmd/ciatto-cli &&
    wc -c cli && go test -c -o probe ./cmd/ciatto-cli)
done
for p in base packed packed base base packed
do
  echo "$p"
  "$tmp/$p/probe" -test.run '^TestNanoReceipt$' -test.v
done
```
