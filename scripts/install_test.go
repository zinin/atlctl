package scripts_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func buildTestArchive(t *testing.T, ver, goos, goarch string) (archiveName string, archiveBytes []byte, checksumLine string) {
	t.Helper()

	binName := "atlctl"
	if goos == "windows" {
		binName = "atlctl.exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-ldflags", "-X github.com/zinin/atlctl/internal/version.Version="+ver, "-o", binPath, "../cmd/atlctl")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build atlctl for install test: %v\n%s", err, string(out))
	}
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatalf("read built binary: %v", err)
	}

	var buf bytes.Buffer
	if goos == "windows" {
		archiveName = fmt.Sprintf("atlctl_%s_%s_%s.zip", ver, goos, goarch)
		zw := zip.NewWriter(&buf)
		fw, err := zw.Create(binName)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := fw.Write(binBytes); err != nil {
			t.Fatalf("zip write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zip close: %v", err)
		}
	} else {
		archiveName = fmt.Sprintf("atlctl_%s_%s_%s.tar.gz", ver, goos, goarch)
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		hdr := &tar.Header{
			Name: binName,
			Mode: 0o755,
			Size: int64(len(binBytes)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write(binBytes); err != nil {
			t.Fatalf("tar write: %v", err)
		}
		if err := tw.Close(); err != nil {
			t.Fatalf("tar close: %v", err)
		}
		if err := gw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
	}

	archiveBytes = buf.Bytes()
	sum := sha256.Sum256(archiveBytes)
	checksumLine = fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)
	return archiveName, archiveBytes, checksumLine
}

func loadGoReleaserArtifacts(t *testing.T, distDir, goos, goarch string) (ver, archiveName string, archiveBytes []byte, checksums string) {
	t.Helper()

	metaPath := filepath.Join(distDir, "metadata.json")
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read GoReleaser metadata %s: %v", metaPath, err)
	}
	var meta struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("parse GoReleaser metadata %s: %v", metaPath, err)
	}
	ver = strings.TrimPrefix(strings.TrimSpace(meta.Version), "v")
	if ver == "" {
		t.Fatalf("GoReleaser metadata %s has empty version", metaPath)
	}

	if artRaw, err := os.ReadFile(filepath.Join(distDir, "artifacts.json")); err == nil {
		var artifacts []struct {
			Name   string `json:"name"`
			GOOS   string `json:"goos"`
			GOARCH string `json:"goarch"`
			Type   string `json:"type"`
		}
		if err := json.Unmarshal(artRaw, &artifacts); err == nil {
			for _, a := range artifacts {
				if strings.EqualFold(a.Type, "Archive") && a.GOOS == goos && a.GOARCH == goarch && a.Name != "" {
					archiveName = a.Name
					break
				}
			}
		}
	}
	if archiveName == "" {
		ext := ".tar.gz"
		if goos == "windows" {
			ext = ".zip"
		}
		archiveName = fmt.Sprintf("atlctl_%s_%s_%s%s", ver, goos, goarch, ext)
	}

	archivePath := filepath.Join(distDir, archiveName)
	archiveBytes, err = os.ReadFile(archivePath)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skipf("ATLCTL_INSTALL_TEST_DIST=%s does not contain an archive for %s/%s (%s)", distDir, goos, goarch, archiveName)
		}
		t.Fatalf("read GoReleaser archive %s: %v", archivePath, err)
	}

	checksumsPath := filepath.Join(distDir, "checksums.txt")
	checksumsBytes, err := os.ReadFile(checksumsPath)
	if err != nil {
		t.Fatalf("read GoReleaser checksums %s: %v", checksumsPath, err)
	}
	return ver, archiveName, archiveBytes, string(checksumsBytes)
}

func TestInstallScriptLinuxMacOSAndWindows(t *testing.T) {
	var ver, archiveName, goodChecksum string
	var archiveBytes []byte
	if distDir := strings.TrimSpace(os.Getenv("ATLCTL_INSTALL_TEST_DIST")); distDir != "" {
		ver, archiveName, archiveBytes, goodChecksum = loadGoReleaserArtifacts(t, distDir, runtime.GOOS, runtime.GOARCH)
	} else {
		ver = "0.1.0"
		archiveName, archiveBytes, goodChecksum = buildTestArchive(t, ver, runtime.GOOS, runtime.GOARCH)
	}
	badChecksum := strings.Repeat("0", 64) + "  " + archiveName + "\n"
	missingChecksum := strings.Repeat("a", 64) + "  atlctl_" + ver + "_other_arch.tar.gz\n"

	var checksumMode atomic.Int32 // 0=good, 1=corrupt, 2=missing
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v" + ver + "/" + archiveName:
			_, _ = w.Write(archiveBytes)
		case "/v" + ver + "/checksums.txt":
			switch checksumMode.Load() {
			case 1:
				_, _ = w.Write([]byte(badChecksum))
			case 2:
				_, _ = w.Write([]byte(missingChecksum))
			default:
				_, _ = w.Write([]byte(goodChecksum))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fakeHome := t.TempDir()
	runInstallerWithEnv := func(extraEnv []string, extraArgs ...string) (string, error) {
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			args := append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "install.ps1", "-Version", ver}, extraArgs...)
			cmd = exec.Command("powershell", args...)
		} else {
			args := append([]string{"install.sh", "--version", ver}, extraArgs...)
			cmd = exec.Command("sh", args...)
		}
		overrides := append([]string{
			"ATLCTL_INSTALL_BASE_URL=" + srv.URL,
			"HOME=" + fakeHome,
			"USERPROFILE=" + fakeHome,
		}, extraEnv...)
		cmd.Env = mergeEnv(os.Environ(), overrides)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	runInstaller := func(extraArgs ...string) (string, error) {
		return runInstallerWithEnv(nil, extraArgs...)
	}

	// 1. Fresh install succeeds and installed binary executes.
	out, err := runInstaller()
	if err != nil {
		t.Fatalf("fresh install failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "installed atlctl "+ver) {
		t.Fatalf("unexpected install output: %q", out)
	}
	binName := "atlctl"
	if runtime.GOOS == "windows" {
		binName = "atlctl.exe"
	}
	installedPath := filepath.Join(fakeHome, ".local", "bin", binName)
	verOut, err := exec.Command(installedPath, "version").CombinedOutput()
	if err != nil || !strings.Contains(string(verOut), "atlctl "+ver) {
		t.Fatalf("installed binary version failed: err=%v out=%q", err, string(verOut))
	}
	origBytes, err := os.ReadFile(installedPath)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}

	// 2. Idempotent re-install succeeds.
	if out2, err := runInstaller(); err != nil {
		t.Fatalf("re-install failed: %v\n%s", err, out2)
	}

	// 3. Corrupted checksum fails non-zero and leaves existing binary content unchanged.
	checksumMode.Store(1)
	if out3, err := runInstaller(); err == nil {
		t.Fatalf("expected checksum mismatch to fail, got success: %s", out3)
	}
	afterCorrupt, err := os.ReadFile(installedPath)
	if err != nil || !bytes.Equal(afterCorrupt, origBytes) {
		t.Fatalf("existing binary changed after checksum failure: err=%v len=%d/%d", err, len(afterCorrupt), len(origBytes))
	}

	// 4. Missing checksum entry fails non-zero and leaves existing binary content unchanged.
	checksumMode.Store(2)
	if out4, err := runInstaller(); err == nil {
		t.Fatalf("expected missing checksum entry to fail, got success: %s", out4)
	}
	afterMissing, err := os.ReadFile(installedPath)
	if err != nil || !bytes.Equal(afterMissing, origBytes) {
		t.Fatalf("existing binary changed after missing checksum failure: err=%v", err)
	}

	// 5. Unix-only tests: --add-to-path, bash on Darwin ~/.bash_profile, unsupported arch.
	checksumMode.Store(0)
	if runtime.GOOS != "windows" {
		// --add-to-path writes PATH export to shell rc (idempotent).
		expectedRC := filepath.Join(fakeHome, ".bashrc")
		if runtime.GOOS == "darwin" {
			expectedRC = filepath.Join(fakeHome, ".bash_profile")
		}
		outPath, err := runInstallerWithEnv([]string{"SHELL=/bin/bash"}, "--add-to-path")
		if err != nil {
			t.Fatalf("--add-to-path failed: %v\n%s", err, outPath)
		}
		rcBytes, err := os.ReadFile(expectedRC)
		if err != nil || !strings.Contains(string(rcBytes), `export PATH="$HOME/.local/bin:$PATH"`) {
			t.Fatalf("expected PATH export in %s, err=%v content=%q", expectedRC, err, string(rcBytes))
		}
		// Second --add-to-path does not duplicate the line.
		if _, err := runInstallerWithEnv([]string{"SHELL=/bin/bash"}, "--add-to-path"); err != nil {
			t.Fatalf("second --add-to-path failed: %v", err)
		}
		rcBytes2, _ := os.ReadFile(expectedRC)
		if count := strings.Count(string(rcBytes2), `export PATH="$HOME/.local/bin:$PATH"`); count != 1 {
			t.Fatalf("expected PATH line once in %s, got %d", expectedRC, count)
		}

		// Unsupported architecture fails with clear error.
		fakeBin := t.TempDir()
		unameShim := filepath.Join(fakeBin, "uname")
		shimBody := "#!/bin/sh\nif [ \"$1\" = \"-s\" ]; then echo Linux; else echo mips64; fi\n"
		if err := os.WriteFile(unameShim, []byte(shimBody), 0o755); err != nil {
			t.Fatalf("write uname shim: %v", err)
		}
		outArch, err := runInstallerWithEnv([]string{"PATH=" + fakeBin + ":" + os.Getenv("PATH")})
		if err == nil || !strings.Contains(outArch, "unsupported architecture") {
			t.Fatalf("expected unsupported architecture error, err=%v out=%q", err, outArch)
		}

		// Darwin + bash writes to ~/.bash_profile.
		darwinArchiveName := fmt.Sprintf("atlctl_%s_darwin_amd64.tar.gz", ver)
		var dbuf bytes.Buffer
		gw := gzip.NewWriter(&dbuf)
		tw := tar.NewWriter(gw)
		dummyBin := []byte("#!/bin/sh\necho dummy\n")
		_ = tw.WriteHeader(&tar.Header{Name: "atlctl", Mode: 0o755, Size: int64(len(dummyBin))})
		_, _ = tw.Write(dummyBin)
		_ = tw.Close()
		_ = gw.Close()
		dsum := sha256.Sum256(dbuf.Bytes())
		dchk := fmt.Sprintf("%s  %s\n", hex.EncodeToString(dsum[:]), darwinArchiveName)
		dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v" + ver + "/" + darwinArchiveName:
				_, _ = w.Write(dbuf.Bytes())
			case "/v" + ver + "/checksums.txt":
				_, _ = w.Write([]byte(dchk))
			default:
				w.WriteHeader(404)
			}
		}))
		defer dsrv.Close()

		darwinHome := t.TempDir()
		darwinBin := t.TempDir()
		darwinShim := "#!/bin/sh\nif [ \"$1\" = \"-s\" ]; then echo Darwin; else echo x86_64; fi\n"
		_ = os.WriteFile(filepath.Join(darwinBin, "uname"), []byte(darwinShim), 0o755)
		dcmd := exec.Command("sh", "install.sh", "--version", ver, "--add-to-path")
		dcmd.Env = append(os.Environ(),
			"ATLCTL_INSTALL_BASE_URL="+dsrv.URL,
			"HOME="+darwinHome,
			"SHELL=/bin/bash",
			"PATH="+darwinBin+":"+os.Getenv("PATH"),
		)
		if dout, derr := dcmd.CombinedOutput(); derr != nil {
			t.Fatalf("darwin bash install failed: %v\n%s", derr, string(dout))
		}
		bpBytes, err := os.ReadFile(filepath.Join(darwinHome, ".bash_profile"))
		if err != nil || !strings.Contains(string(bpBytes), `export PATH="$HOME/.local/bin:$PATH"`) {
			t.Fatalf("expected Darwin bash to update ~/.bash_profile, err=%v content=%q", err, string(bpBytes))
		}
	} else {
		// Windows unsupported architecture check.
		outArch, err := runInstallerWithEnv([]string{"PROCESSOR_ARCHITECTURE=x86"})
		if err == nil || !strings.Contains(strings.ToLower(outArch), "unsupported architecture") {
			t.Fatalf("expected unsupported architecture error on Windows, err=%v out=%q", err, outArch)
		}
	}
}

func TestInstallScriptReadsPackageJSONVersion(t *testing.T) {
	ver := "0.1.0-pkg"
	archiveName, archiveBytes, goodChecksum := buildTestArchive(t, ver, runtime.GOOS, runtime.GOARCH)

	var requestedPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPaths = append(requestedPaths, r.URL.Path)
		switch r.URL.Path {
		case "/v" + ver + "/" + archiveName:
			_, _ = w.Write(archiveBytes)
		case "/v" + ver + "/checksums.txt":
			_, _ = w.Write([]byte(goodChecksum))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Simulate an OpenCode packed install containing package.json + scripts/
	// without .claude-plugin/plugin.json.
	pkgRoot := t.TempDir()
	scriptsDir := filepath.Join(pkgRoot, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	scriptName := "install.sh"
	if runtime.GOOS == "windows" {
		scriptName = "install.ps1"
	}
	scriptSrc, err := os.ReadFile(scriptName)
	if err != nil {
		t.Fatalf("read %s: %v", scriptName, err)
	}
	scriptDst := filepath.Join(scriptsDir, scriptName)
	if err := os.WriteFile(scriptDst, scriptSrc, 0o755); err != nil {
		t.Fatalf("write %s: %v", scriptDst, err)
	}
	pkgJSON := fmt.Sprintf("{\"name\":\"atlctl\",\"version\":\"%s\"}\n", ver)
	if err := os.WriteFile(filepath.Join(pkgRoot, "package.json"), []byte(pkgJSON), 0o644); err != nil {
		t.Fatalf("write package.json: %v", err)
	}

	fakeHome := t.TempDir()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptDst)
	} else {
		cmd = exec.Command("sh", scriptDst)
	}
	cmd.Env = mergeEnv(os.Environ(), []string{
		"ATLCTL_INSTALL_BASE_URL=" + srv.URL,
		"HOME=" + fakeHome,
		"USERPROFILE=" + fakeHome,
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install without --version using package.json failed: %v\noutput: %s\nrequested: %v", err, string(out), requestedPaths)
	}
	if !strings.Contains(string(out), "installed atlctl "+ver) {
		t.Fatalf("expected installed atlctl %s, got %q", ver, string(out))
	}
}

func mergeEnv(base, overrides []string) []string {
	fold := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if fold {
			return strings.ToUpper(k)
		}
		return k
	}
	overrideKeys := make(map[string]struct{}, len(overrides))
	for _, kv := range overrides {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overrideKeys[normKey(k)] = struct{}{}
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, replaced := overrideKeys[normKey(k)]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	return append(out, overrides...)
}
