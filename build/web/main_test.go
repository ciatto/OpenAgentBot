package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

func TestLockPackagePinsVersionAndHash(t *testing.T) {
	digest := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{73}, 64))
	record := "    \"react\": [\"react@19.2.8\", \"\", {}, \"sha512-" + digest + "\"],\n"
	version, sum, err := lockPackage(record, "react")
	if err != nil || version != "19.2.8" || len(sum) != 64 {
		t.Fatalf("parse lock: %s: %v", version, err)
	}
	if _, _, err := lockPackage(record+record, "react"); err == nil {
		t.Fatal("ambiguous lock accepted")
	}
	if _, _, err := lockPackage(record, "react-dom"); err == nil {
		t.Fatal("different package accepted")
	}
}

func archiveEntry(t *testing.T, filename string, kind byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	a := tar.NewWriter(z)
	if err := a.WriteHeader(&tar.Header{Name: filename, Mode: 0644, Typeflag: kind, Linkname: "../other"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestExtractRejectsTraversalAndLinks(t *testing.T) {
	for name, typ := range map[string]byte{"package/../../outside": tar.TypeReg, "package/symlink": tar.TypeSymlink, "package/hardlink": tar.TypeLink} {
		d := t.TempDir()
		if err := extract(archiveEntry(t, name, typ), filepath.Join(d, "module")); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	if err := extract(archiveEntry(t, "package/index.js", tar.TypeReg), t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestCompressionReconstructsExactBytes(t *testing.T) {
	d := t.TempDir()
	desired := []byte(strings.Repeat("const test = 'same exact file';\n", 120))
	f := filepath.Join(d, "index.js")
	if err := os.WriteFile(f, desired, 0644); err != nil {
		t.Fatal(err)
	}
	if err := compress(d); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"gz", "br"} {
		raw, err := os.ReadFile(f + "." + suffix)
		if err != nil {
			t.Fatal(err)
		}
		var reader io.Reader
		if suffix == "gz" {
			g, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			reader = g
		} else {
			reader = brotli.NewReader(bytes.NewReader(raw))
		}
		got, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(got, desired) {
			t.Fatalf("%s round trip failed: %v", suffix, err)
		}
	}
}
