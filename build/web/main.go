package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/evanw/esbuild/pkg/api"
)

const packageLimit = 64 << 20
const expandedLimit = 128 << 20
const sourceScript = `<script type="module" src="/src/main.tsx"></script>`

var archiveClient = &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var safeAsset = regexp.MustCompile(`^assets/index-[A-Z2-7]{8}\.(css|js)$`)

func main() {
	web := flag.String("web", "../../web", "AgentBot web source")
	flag.Parse()
	if err := build(*web); err != nil {
		fmt.Fprintln(os.Stderr, "AgentBot native web build:", err)
		os.Exit(1)
	}
}

func lockPackage(lock string, name string) (string, []byte, error) {
	prefix := regexp.QuoteMeta(name)
	m := regexp.MustCompile(`(?m)^\s*"`+prefix+`": \["`+prefix+`@([0-9]+\.[0-9]+\.[0-9]+)",[^\r\n]*"sha512-([A-Za-z0-9+/=]+)"\],?$`).FindAllStringSubmatch(lock, -1)
	if len(m) != 1 {
		return "", nil, fmt.Errorf("missing or ambiguous locked dependency %s", name)
	}
	sum, err := base64.StdEncoding.Strict().DecodeString(m[0][2])
	if err != nil || len(sum) != sha512.Size {
		return "", nil, fmt.Errorf("invalid checksum for %s", name)
	}
	return m[0][1], sum, nil
}

func install(lock, modules, name string) error {
	version, expected, err := lockPackage(lock, name)
	if err != nil {
		return err
	}
	u := "https://registry.npmjs.org/" + name + "/-/" + path.Base(name) + "-" + version + ".tgz"
	reply, err := archiveClient.Get(u)
	if err != nil {
		return err
	}
	defer reply.Body.Close()
	if reply.StatusCode != http.StatusOK {
		return fmt.Errorf("registry returned %d for %s", reply.StatusCode, name)
	}
	data, err := io.ReadAll(io.LimitReader(reply.Body, packageLimit+1))
	if err != nil {
		return err
	}
	if len(data) > packageLimit {
		return fmt.Errorf("oversized archive for %s", name)
	}
	actual := sha512.Sum512(data)
	if !bytes.Equal(actual[:], expected) {
		return fmt.Errorf("archive integrity failed for %s", name)
	}
	return extract(data, filepath.Join(modules, filepath.FromSlash(name)))
}

func extract(data []byte, dst string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gz.Close()
	files := tar.NewReader(io.LimitReader(gz, expandedLimit))
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	total := int64(0)
	for i := 0; i < 10000; i++ {
		h, err := files.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		_, relative, ok := strings.Cut(strings.TrimSuffix(h.Name, "/"), "/")
		if !ok && h.Typeflag == tar.TypeDir {
			continue
		}
		if !ok || !fs.ValidPath(relative) || relative == "." || strings.Contains(relative, "\\") || strings.HasPrefix(h.Name, "/") {
			return errors.New("invalid package entry")
		}
		target := filepath.Join(dst, filepath.FromSlash(relative))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if h.Size < 0 || total > expandedLimit {
				return errors.New("package extraction limit exceeded")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, files)
			if err := errors.Join(copyErr, f.Close()); err != nil {
				return err
			}
		default:
			return errors.New("unsupported package entry")
		}
	}
	return errors.New("package entry limit exceeded")
}

func build(web string) error {
	web, err := filepath.Abs(web)
	if err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return errors.New("native release build runs on Linux")
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		return errors.New("unsupported native TypeScript architecture")
	}
	compiler := "@typescript/typescript-linux-" + arch
	lock, err := os.ReadFile(filepath.Join(web, "bun.lock"))
	if err != nil {
		return err
	}
	dist := filepath.Join(web, "dist")
	if _, err := os.Lstat(dist); !errors.Is(err, os.ErrNotExist) {
		return errors.New("build requires a clean web/dist")
	}
	modules := filepath.Join(web, "node_modules")
	if err := os.Mkdir(modules, 0700); err != nil {
		return fmt.Errorf("build requires a clean web/node_modules: %w", err)
	}
	defer os.RemoveAll(modules)
	for _, dep := range []string{"react", "react-dom", "scheduler", "@types/react", "@types/react-dom", "csstype", compiler} {
		if err := install(string(lock), modules, dep); err != nil {
			return err
		}
	}
	tsc := filepath.Join(modules, filepath.FromSlash(compiler), "lib", "tsc")
	if err := os.Chmod(tsc, 0755); err != nil {
		return err
	}
	check := exec.Command(tsc, "--noEmit", "--project", "tsconfig.json", "--pretty", "false")
	check.Dir, check.Stdout, check.Stderr = web, os.Stdout, os.Stderr
	if err := check.Run(); err != nil {
		return fmt.Errorf("native TypeScript check: %w", err)
	}
	stage, err := os.MkdirTemp(web, ".native-dist-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err := os.CopyFS(stage, os.DirFS(filepath.Join(web, "public"))); err != nil {
		return err
	}
	out := api.Build(api.BuildOptions{
		AbsWorkingDir: web, EntryPoints: []string{"src/main.tsx"}, Outdir: stage, Write: true, Bundle: true,
		EntryNames: "assets/index-[hash]", ChunkNames: "assets/chunk-[hash]", AssetNames: "assets/[name]-[hash]",
		Platform: api.PlatformBrowser, Target: api.ES2022, Format: api.FormatESModule, Splitting: true, JSX: api.JSXAutomatic,
		Define: map[string]string{"process.env.NODE_ENV": `"production"`}, Metafile: true,
		MinifyWhitespace: true, MinifyIdentifiers: true, MinifySyntax: true, LogLevel: api.LogLevelWarning,
		Loader: map[string]api.Loader{".woff2": api.LoaderFile, ".woff": api.LoaderFile, ".png": api.LoaderFile, ".svg": api.LoaderFile, ".webp": api.LoaderFile},
	})
	if len(out.Errors) > 0 {
		return errors.New("native JavaScript/CSS bundling failed")
	}
	if err := writeEntry(web, stage, out.Metafile); err != nil {
		return err
	}
	if err := compress(stage); err != nil {
		return err
	}
	if err := filepath.WalkDir(stage, func(file string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return os.Chmod(file, 0755)
		}
		if e.Type().IsRegular() {
			return os.Chmod(file, 0644)
		}
		return errors.New("unexpected output file type")
	}); err != nil {
		return err
	}
	return os.Rename(stage, dist)
}

func writeEntry(web, stage, meta string) error {
	var info struct {
		Outputs map[string]struct {
			EntryPoint string
			CSSBundle  string
		}
	}
	if err := json.Unmarshal([]byte(meta), &info); err != nil {
		return err
	}
	var scripts, styles []string
	for output, result := range info.Outputs {
		if result.EntryPoint == "src/main.tsx" && filepath.Ext(output) == ".js" {
			rel, err := filepath.Rel(stage, filepath.Join(web, output))
			if err != nil {
				return err
			}
			if !safeAsset.MatchString(filepath.ToSlash(rel)) {
				return errors.New("unexpected entry script")
			}
			scripts = append(scripts, `<script type="module" src="/`+filepath.ToSlash(rel)+`" crossorigin></script>`)
			if result.CSSBundle != "" {
				css, err := filepath.Rel(stage, filepath.Join(web, result.CSSBundle))
				if err != nil {
					return err
				}
				if !safeAsset.MatchString(filepath.ToSlash(css)) {
					return errors.New("unexpected entry CSS")
				}
				styles = append(styles, `<link rel="stylesheet" href="/`+filepath.ToSlash(css)+`" crossorigin>`)
			}
		}
	}
	if len(scripts) != 1 || len(styles) != 1 {
		return errors.New("unexpected count of entry assets")
	}
	src, err := os.ReadFile(filepath.Join(web, "index.html"))
	if err != nil {
		return err
	}
	if bytes.Count(src, []byte(sourceScript)) != 1 || bytes.Count(src, []byte("</head>")) != 1 {
		return errors.New("unexpected HTML asset markers")
	}
	index := strings.Replace(string(src), sourceScript, scripts[0], 1)
	index = strings.Replace(index, "</head>", strings.Join(styles, "\n")+"\n</head>", 1)
	return os.WriteFile(filepath.Join(stage, "index.html"), []byte(index), 0644)
}

func compress(stage string) error {
	return filepath.WalkDir(stage, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		switch filepath.Ext(file) {
		case ".html", ".js", ".css", ".json", ".xml", ".txt", ".md", ".svg":
		default:
			return nil
		}
		data, err := os.ReadFile(file)
		if err != nil || len(data) < 128 {
			return err
		}
		var gz, br bytes.Buffer
		g, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		b := brotli.NewWriterLevel(&br, 9)
		for _, w := range []io.WriteCloser{g, b} {
			_, err := w.Write(data)
			if err := errors.Join(err, w.Close()); err != nil {
				return err
			}
		}
		for _, asset := range []struct {
			suffix string
			data   []byte
		}{{".br", br.Bytes()}, {".gz", gz.Bytes()}} {
			if len(asset.data) < len(data) {
				if err := os.WriteFile(file+asset.suffix, asset.data, 0644); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
