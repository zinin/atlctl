package scripts_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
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

func TestInstallScriptLinuxMacOSAndWindows(t *testing.T) {
	ver := "0.1.0"
	archiveName, archiveBytes, goodChecksum := buildTestArchive(t, ver, runtime.GOOS, runtime.GOARCH)
	badChecksum := strings.Repeat("0", 64) + "  " + archiveName + "\n"

	var corrupt atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v" + ver + "/" + archiveName:
			_, _ = w.Write(archiveBytes)
		case "/v" + ver + "/checksums.txt":
			if corrupt.Load() {
				_, _ = w.Write([]byte(badChecksum))
			} else {
				_, _ = w.Write([]byte(goodChecksum))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fakeHome := t.TempDir()
	runInstaller := func(extraArgs ...string) (string, error) {
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			args := append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "install.ps1", "-Version", ver}, extraArgs...)
			cmd = exec.Command("powershell", args...)
		} else {
			args := append([]string{"install.sh", "--version", ver}, extraArgs...)
			cmd = exec.Command("sh", args...)
		}
		env := append(os.Environ(),
			"ATLCTL_INSTALL_BASE_URL="+srv.URL,
			"HOME="+fakeHome,
			"USERPROFILE="+fakeHome,
		)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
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

	// 2. Idempotent re-install succeeds.
	if out2, err := runInstaller(); err != nil {
		t.Fatalf("re-install failed: %v\n%s", err, out2)
	}

	// 3. Corrupted checksum fails non-zero and does NOT overwrite existing binary.
	corrupt.Store(true)
	if out3, err := runInstaller(); err == nil {
		t.Fatalf("expected checksum mismatch to fail, got success: %s", out3)
	}
	if _, err := os.Stat(installedPath); err != nil {
		t.Fatalf("existing binary should remain intact after checksum failure: %v", err)
	}
}
