package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func TestWikiConvertOfflineMarkdownAndStorage(t *testing.T) {
	t.Run("to_storage_from_file_and_stdin_offline", func(t *testing.T) {
		tmp := t.TempDir()
		missingCfg := filepath.Join(tmp, "nonexistent", "config.yaml")
		bogusEnv := map[string]string{
			"ATLCTL_PROFILE": "nonexistent-profile",
			"ATLCTL_URL":     "://not-a-url",
			"ATLCTL_TOKEN":   "unused-secret-token",
			"ATLCTL_PRODUCT": "invalid-product",
		}

		mdInput := "# Title\r\n\r\nHello **world**.\r\n"
		mdFile := filepath.Join(tmp, "guide.md")
		if err := os.WriteFile(mdFile, []byte(mdInput), 0o600); err != nil {
			t.Fatal(err)
		}
		want := "<h1>Title</h1><p>Hello <strong>world</strong>.</p>\n"

		cases := []struct {
			name  string
			stdin string
			args  []string
		}{
			{
				name: "file",
				args: []string{"--config", missingCfg, "wiki", "convert", "--to", "storage", mdFile},
			},
			{
				name:  "stdin_omitted_arg",
				stdin: mdInput,
				args:  []string{"--config", missingCfg, "wiki", "convert", "--to", "storage"},
			},
			{
				name:  "stdin_dash_arg",
				stdin: mdInput,
				args:  []string{"--config", missingCfg, "wiki", "convert", "--to", " STORAGE ", "-"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				code, out, errOut := runCLI(t, missingCfg, tmp, tc.stdin, bogusEnv, tc.args...)
				if code != 0 {
					t.Fatalf("expected exit 0, got %d\nstdout: %s\nstderr: %s", code, out, errOut)
				}
				if out != want {
					t.Fatalf("unexpected stdout:\ngot:  %q\nwant: %q", out, want)
				}
				if strings.HasPrefix(out, "[") {
					t.Fatalf("expected raw output with no [profile · host] banner, got %q", out)
				}
				if errOut != "" {
					t.Fatalf("expected empty stderr, got %q", errOut)
				}
			})
		}

		// Empty input produces empty stdout (no spurious newline).
		code, out, errOut := runCLI(t, missingCfg, tmp, "", bogusEnv, "--config", missingCfg, "wiki", "convert", "--to", "storage")
		if code != 0 || out != "" || errOut != "" {
			t.Fatalf("empty input: code=%d out=%q err=%q", code, out, errOut)
		}
	})

	t.Run("to_md_from_file_and_stdin_with_flags", func(t *testing.T) {
		tmp := t.TempDir()
		missingCfg := filepath.Join(tmp, "does-not-exist.yaml")
		bogusEnv := map[string]string{
			"ATLCTL_PROFILE": "missing",
			"ATLCTL_URL":     "https://bogus.invalid",
			"ATLCTL_TOKEN":   "bogus",
			"ATLCTL_PRODUCT": "bogus",
		}
		storageInput := `<p><ac:link><ri:page ri:content-title="Home"/></ac:link> ` +
			`<ac:link><ri:attachment ri:filename="report.pdf"/></ac:link> ` +
			`<ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">PROJ-42</ac:parameter></ac:structured-macro> ` +
			`<ac:link><ri:user ri:userkey="u12345"/></ac:link></p>` +
			`<p><ac:image><ri:attachment ri:filename="diagram.png"/></ac:image></p>`

		storageFile := filepath.Join(tmp, "page.xml")
		if err := os.WriteFile(storageFile, []byte(storageInput), 0o600); err != nil {
			t.Fatal(err)
		}

		checkMD := func(t *testing.T, code int, out, errOut string) {
			t.Helper()
			if code != 0 {
				t.Fatalf("expected exit 0, got %d\nstdout: %s\nstderr: %s", code, out, errOut)
			}
			if strings.HasPrefix(out, "[profile") || strings.Contains(out, " · ") {
				t.Fatalf("expected no profile banner, got %q", out)
			}
			for _, sub := range []string{
				"[Home](https://wiki.example.com/display/DEV/Home)",
				"[report.pdf](attachment:report.pdf)",
				"[PROJ-42](https://jira.example.com/browse/PROJ-42)",
				"[@user](user:key:u12345)",
				"![](attachment:diagram.png)",
			} {
				if !strings.Contains(out, sub) {
					t.Fatalf("expected %q in output:\n%s", sub, out)
				}
			}
			if !strings.HasSuffix(out, "\n") {
				t.Fatalf("expected trailing newline, got %q", out)
			}
		}

		// From file.
		code, out, errOut := runCLI(t, missingCfg, tmp, "", bogusEnv,
			"wiki", "convert", "--to", "md",
			"--space", "DEV",
			"--base-url", "https://wiki.example.com/",
			"--jira-url", "https://jira.example.com/",
			storageFile,
		)
		checkMD(t, code, out, errOut)

		// From stdin (omitted arg).
		code, out, errOut = runCLI(t, missingCfg, tmp, storageInput, bogusEnv,
			"wiki", "convert", "--to", "md",
			"--space", "DEV",
			"--base-url", "https://wiki.example.com",
			"--jira-url", "https://jira.example.com",
		)
		checkMD(t, code, out, errOut)

		// From stdin ('-' arg).
		code, out, errOut = runCLI(t, missingCfg, tmp, storageInput, bogusEnv,
			"wiki", "convert", "--to", "md",
			"--space", "DEV",
			"--base-url", "https://wiki.example.com",
			"--jira-url", "https://jira.example.com",
			"-",
		)
		checkMD(t, code, out, errOut)
	})

	t.Run("to_storage_with_base_url_and_page_id", func(t *testing.T) {
		tmp := t.TempDir()
		md := strings.Join([]string{
			"See [Home](https://wiki.example.com/display/DEV/Home).",
			"New [doc.pdf](attachment:doc.pdf) and legacy [Legacy Doc](https://wiki.example.com/download/attachments/123/doc.pdf).",
		}, "\n\n") + "\n"

		code, out, errOut := runCLI(t, "", tmp, md, nil,
			"wiki", "convert", "--to", "storage",
			"--base-url", "https://wiki.example.com/",
			"--page-id", "123",
		)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d\nstdout: %s\nstderr: %s", code, out, errOut)
		}
		for _, sub := range []string{
			`<ac:link><ri:page ri:content-title="Home" ri:space-key="DEV"/></ac:link>`,
			`<ac:link><ri:attachment ri:filename="doc.pdf"/></ac:link>`,
			`<ac:link><ri:attachment ri:filename="doc.pdf"/><ac:plain-text-link-body><![CDATA[Legacy Doc]]></ac:plain-text-link-body></ac:link>`,
		} {
			if !strings.Contains(out, sub) {
				t.Fatalf("expected %q in storage output:\n%s", sub, out)
			}
		}
	})

	t.Run("output_file_text_and_json", func(t *testing.T) {
		tmp := t.TempDir()
		md := "# Heading\n\nParagraph text.\n"
		wantBody := "<h1>Heading</h1><p>Paragraph text.</p>"

		// Plain text stdout with -o FILE.
		outFileText := filepath.Join(tmp, "out-text.xml")
		code, out, errOut := runCLI(t, "", tmp, md, nil,
			"wiki", "convert", "--to", "storage", "-o", outFileText,
		)
		if code != 0 {
			t.Fatalf("text -o failed: code=%d out=%q err=%q", code, out, errOut)
		}
		rawText, err := os.ReadFile(outFileText)
		if err != nil {
			t.Fatalf("read %s: %v", outFileText, err)
		}
		if string(rawText) != wantBody {
			t.Fatalf("file content mismatch:\ngot:  %q\nwant: %q", string(rawText), wantBody)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(outFileText)
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Fatalf("expected 0600 mode on %s, got %04o", outFileText, perm)
			}
		}
		wantStdout := "written: " + outFileText + " (" + jsonIntString(len(wantBody)) + " bytes)\n"
		if out != wantStdout {
			t.Fatalf("text -o stdout mismatch:\ngot:  %q\nwant: %q", out, wantStdout)
		}

		// --json with -o FILE writes raw body to FILE and JSON envelope to stdout.
		outFileJSON := filepath.Join(tmp, "out-json.xml")
		code, out, errOut = runCLI(t, "", tmp, md, nil,
			"wiki", "convert", "--to", "storage", "-o", outFileJSON, "--json",
		)
		if code != 0 {
			t.Fatalf("json -o failed: code=%d out=%q err=%q", code, out, errOut)
		}
		rawJSONFile, err := os.ReadFile(outFileJSON)
		if err != nil {
			t.Fatalf("read %s: %v", outFileJSON, err)
		}
		if string(rawJSONFile) != wantBody {
			t.Fatalf("json -o file must contain raw body, not JSON envelope:\ngot:  %q\nwant: %q", string(rawJSONFile), wantBody)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(outFileJSON)
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Fatalf("expected 0600 mode on %s, got %04o", outFileJSON, perm)
			}
		}
		var env struct {
			SchemaVersion int `json:"schema_version"`
			Data          struct {
				Written string `json:"written"`
				Bytes   int    `json:"bytes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("unmarshal json -o stdout: %v\nraw: %s", err, out)
		}
		if env.SchemaVersion != output.SchemaVersion || env.Data.Written != outFileJSON || env.Data.Bytes != len(wantBody) {
			t.Fatalf("unexpected json -o envelope: %+v (want written=%s bytes=%d)", env, outFileJSON, len(wantBody))
		}

		// --to md plain text stdout with -o FILE.
		wantMD := "# Heading\n\nParagraph text."
		outMDText := filepath.Join(tmp, "out-text.md")
		code, out, errOut = runCLI(t, "", tmp, wantBody, nil,
			"wiki", "convert", "--to", "md", "-o", outMDText,
		)
		if code != 0 {
			t.Fatalf("md text -o failed: code=%d out=%q err=%q", code, out, errOut)
		}
		rawMDText, err := os.ReadFile(outMDText)
		if err != nil {
			t.Fatalf("read %s: %v", outMDText, err)
		}
		if string(rawMDText) != wantMD {
			t.Fatalf("md text -o file content mismatch:\ngot:  %q\nwant: %q", string(rawMDText), wantMD)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(outMDText)
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Fatalf("expected 0600 mode on %s, got %04o", outMDText, perm)
			}
		}
		wantMDStdout := "written: " + outMDText + " (" + jsonIntString(len(wantMD)) + " bytes)\n"
		if out != wantMDStdout {
			t.Fatalf("md text -o stdout mismatch:\ngot:  %q\nwant: %q", out, wantMDStdout)
		}

		// --to md --json with -o FILE writes raw Markdown body to FILE and JSON envelope to stdout.
		outMDJSON := filepath.Join(tmp, "out-json.md")
		code, out, errOut = runCLI(t, "", tmp, wantBody, nil,
			"wiki", "convert", "--to", "md", "-o", outMDJSON, "--json",
		)
		if code != 0 {
			t.Fatalf("md json -o failed: code=%d out=%q err=%q", code, out, errOut)
		}
		rawMDJSONFile, err := os.ReadFile(outMDJSON)
		if err != nil {
			t.Fatalf("read %s: %v", outMDJSON, err)
		}
		if string(rawMDJSONFile) != wantMD {
			t.Fatalf("md json -o file must contain raw Markdown body, not JSON envelope:\ngot:  %q\nwant: %q", string(rawMDJSONFile), wantMD)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(outMDJSON)
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Fatalf("expected 0600 mode on %s, got %04o", outMDJSON, perm)
			}
		}
		env = struct {
			SchemaVersion int `json:"schema_version"`
			Data          struct {
				Written string `json:"written"`
				Bytes   int    `json:"bytes"`
			} `json:"data"`
		}{}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("unmarshal md json -o stdout: %v\nraw: %s", err, out)
		}
		if env.SchemaVersion != output.SchemaVersion || env.Data.Written != outMDJSON || env.Data.Bytes != len(wantMD) {
			t.Fatalf("unexpected md json -o envelope: %+v (want written=%s bytes=%d)", env, outMDJSON, len(wantMD))
		}
	})

	t.Run("json_without_output_file", func(t *testing.T) {
		tmp := t.TempDir()

		// --to storage --json
		code, out, errOut := runCLI(t, "", tmp, "# Title\n\nBody\n", nil,
			"wiki", "convert", "--to", "storage", "--json",
		)
		if code != 0 {
			t.Fatalf("json storage failed: code=%d out=%q err=%q", code, out, errOut)
		}
		var rawMap map[string]any
		if err := json.Unmarshal([]byte(out), &rawMap); err != nil {
			t.Fatalf("unmarshal json: %v\n%s", err, out)
		}
		if _, hasProfile := rawMap["profile"]; hasProfile {
			t.Fatalf("expected profile omitted in offline JSON without --profile: %s", out)
		}
		if _, hasInstance := rawMap["instance"]; hasInstance {
			t.Fatalf("expected instance omitted in offline JSON without --base-url: %s", out)
		}
		var env struct {
			SchemaVersion int `json:"schema_version"`
			Data          struct {
				Format string `json:"format"`
				Value  string `json:"value"`
				Bytes  int    `json:"bytes"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		wantVal := "<h1>Title</h1><p>Body</p>"
		if env.SchemaVersion != output.SchemaVersion || env.Data.Format != "storage" || env.Data.Value != wantVal || env.Data.Bytes != len(wantVal) {
			t.Fatalf("unexpected storage json envelope: %+v", env)
		}

		// --to md --json
		code, out, errOut = runCLI(t, "", tmp, "<h1>Title</h1><p>Body</p>", nil,
			"wiki", "convert", "--to", "md", "--json",
		)
		if code != 0 {
			t.Fatalf("json md failed: code=%d out=%q err=%q", code, out, errOut)
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("unmarshal md envelope: %v", err)
		}
		wantMD := "# Title\n\nBody"
		if env.SchemaVersion != output.SchemaVersion || env.Data.Format != "md" || env.Data.Value != wantMD || env.Data.Bytes != len(wantMD) {
			t.Fatalf("unexpected md json envelope: %+v", env)
		}
	})

	t.Run("explicit_profile_flag_offline_and_overrides", func(t *testing.T) {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "config.yaml")
		cfg := config.Empty(cfgPath)
		cfg.DefaultProfile = "work"
		cfg.Profiles["work"] = config.Profile{
			Description: "Work (no tokens configured)",
			Confluence:  "https://wiki.work.example.com",
			Jira:        "https://jira.work.example.com",
		}
		cfg.ProfileOrder = []string{"work"}
		// Deliberately leave cfg.Instances empty to prove no token is required.
		if err := cfg.Save(); err != nil {
			t.Fatalf("save config: %v", err)
		}

		// Ambient ATLCTL_* env vars must be ignored both without and with --profile.
		envNoProfile := map[string]string{
			"ATLCTL_PROFILE": "work",
			"ATLCTL_URL":     "https://env-override.invalid",
			"ATLCTL_TOKEN":   "env-token-ignored",
			"ATLCTL_PRODUCT": "invalid-product",
		}
		envExplicitProfile := map[string]string{
			"ATLCTL_PROFILE": "nonexistent",
			"ATLCTL_URL":     "https://env-override.invalid",
			"ATLCTL_TOKEN":   "env-token-ignored",
			"ATLCTL_PRODUCT": "invalid-product",
		}
		storage := `<p><ac:link><ri:page ri:content-title="Home"/></ac:link> ` +
			`<ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">WORK-9</ac:parameter></ac:structured-macro></p>`

		// Without explicit --profile flag, neither default_profile nor ATLCTL_PROFILE is loaded.
		code, out, errOut := runCLI(t, cfgPath, tmp, storage, envNoProfile,
			"wiki", "convert", "--to", "md", "--space", "DEV",
		)
		if code != 0 {
			t.Fatalf("convert without --profile failed: code=%d out=%q err=%q", code, out, errOut)
		}
		if strings.Contains(out, "wiki.work.example.com") || strings.Contains(out, "jira.work.example.com") {
			t.Fatalf("expected config.yaml to be ignored without explicit --profile, got:\n%s", out)
		}

		// With explicit --profile work, conflicting ATLCTL_PROFILE="nonexistent" is ignored.
		code, out, errOut = runCLI(t, cfgPath, tmp, storage, envExplicitProfile,
			"wiki", "convert", "--to", "md", "--profile", "work", "--space", "DEV",
		)
		if code != 0 {
			t.Fatalf("profile convert failed: code=%d out=%q err=%q", code, out, errOut)
		}
		if !strings.Contains(out, "[Home](https://wiki.work.example.com/display/DEV/Home)") ||
			!strings.Contains(out, "[WORK-9](https://jira.work.example.com/browse/WORK-9)") {
			t.Fatalf("expected profile URLs in output:\n%s", out)
		}

		// JSON envelope reflects profile and resolved base URL.
		code, out, errOut = runCLI(t, cfgPath, tmp, storage, envExplicitProfile,
			"wiki", "convert", "--to", "md", "--profile", "work", "--space", "DEV", "--json",
		)
		if code != 0 {
			t.Fatalf("profile json convert failed: code=%d out=%q err=%q", code, out, errOut)
		}
		var envResp struct {
			Profile  string `json:"profile"`
			Instance string `json:"instance"`
			Data     struct {
				Format string `json:"format"`
				Value  string `json:"value"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &envResp); err != nil {
			t.Fatalf("unmarshal profile json: %v\n%s", err, out)
		}
		if envResp.Profile != "work" || envResp.Instance != "https://wiki.work.example.com" {
			t.Fatalf("unexpected profile/instance in JSON: %+v", envResp)
		}

		// Explicit CLI --base-url and --jira-url override profile values.
		code, out, errOut = runCLI(t, cfgPath, tmp, storage, envExplicitProfile,
			"--profile", "work", "wiki", "convert", "--to", "md",
			"--space", "DEV",
			"--base-url", "https://override-wiki.example.com/",
			"--jira-url", "https://override-jira.example.com/",
		)
		if code != 0 {
			t.Fatalf("override convert failed: code=%d out=%q err=%q", code, out, errOut)
		}
		if !strings.Contains(out, "[Home](https://override-wiki.example.com/display/DEV/Home)") ||
			!strings.Contains(out, "[WORK-9](https://override-jira.example.com/browse/WORK-9)") {
			t.Fatalf("expected CLI overrides in output:\n%s", out)
		}
	})

	t.Run("validation_errors", func(t *testing.T) {
		tmp := t.TempDir()
		cfgPath := filepath.Join(tmp, "config.yaml")
		cfg := config.Empty(cfgPath)
		cfg.Profiles["work"] = config.Profile{Confluence: "https://wiki.work.example.com"}
		cfg.ProfileOrder = []string{"work"}
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}

		badUTF8 := filepath.Join(tmp, "bad-utf8.md")
		if err := os.WriteFile(badUTF8, []byte{0xff, 0xfe, 0xfd}, 0o600); err != nil {
			t.Fatal(err)
		}

		oversized := filepath.Join(tmp, "huge.md")
		f, err := os.Create(oversized)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(maxTextInputBytes + 1); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()

		cases := []struct {
			name     string
			args     []string
			wantExit int
			wantCode string
		}{
			{
				name:     "missing_to",
				args:     []string{"wiki", "convert", "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_to_format",
			},
			{
				name:     "invalid_to",
				args:     []string{"wiki", "convert", "--to", "html", "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_to_format",
			},
			{
				name:     "empty_file_arg",
				args:     []string{"wiki", "convert", "--to", "storage", "", "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_input_path",
			},
			{
				name:     "whitespace_file_arg",
				args:     []string{"wiki", "convert", "--to", "storage", "   ", "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_input_path",
			},
			{
				name:     "missing_file",
				args:     []string{"wiki", "convert", "--to", "storage", filepath.Join(tmp, "missing.md"), "--json"},
				wantExit: output.ExitUsage,
				wantCode: "file_not_found",
			},
			{
				name:     "invalid_utf8_for_storage",
				args:     []string{"wiki", "convert", "--to", "storage", badUTF8, "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_utf8",
			},
			{
				name:     "empty_explicit_profile",
				args:     []string{"wiki", "convert", "--to", "storage", "--profile", "", "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_profile",
			},
			{
				name:     "unknown_profile",
				args:     []string{"wiki", "convert", "--to", "storage", "--profile", "nope", "--json"},
				wantExit: output.ExitConfig,
				wantCode: "profile_not_found",
			},
			{
				name:     "output_dash",
				args:     []string{"wiki", "convert", "--to", "storage", "-o", "-", "--json"},
				wantExit: output.ExitUsage,
				wantCode: "invalid_output_path",
			},
			{
				name:     "oversized_file",
				args:     []string{"wiki", "convert", "--to", "storage", oversized, "--json"},
				wantExit: output.ExitUsage,
				wantCode: "input_too_large",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				code, out, errOut := runCLI(t, cfgPath, tmp, "# Hello\n", nil, tc.args...)
				if code != tc.wantExit {
					t.Fatalf("expected exit %d, got %d\nstdout: %s\nstderr: %s", tc.wantExit, code, out, errOut)
				}
				if tc.wantCode != "" && !strings.Contains(errOut, `"`+tc.wantCode+`"`) {
					t.Fatalf("expected error code %q in stderr:\n%s", tc.wantCode, errOut)
				}
			})
		}

		t.Run("malformed_storage_xml_for_md", func(t *testing.T) {
			code, out, errOut := runCLI(t, cfgPath, tmp, "<p><span></p></span>", nil,
				"wiki", "convert", "--to", "md", "--json",
			)
			if code != output.ExitError || !strings.Contains(errOut, `"storage_parse_error"`) {
				t.Fatalf("expected exit %d storage_parse_error, got code=%d out=%q err=%q", output.ExitError, code, out, errOut)
			}
		})

		t.Run("unsafe_url_for_storage", func(t *testing.T) {
			code, out, errOut := runCLI(t, cfgPath, tmp, "[click](javascript:alert(1))\n", nil,
				"wiki", "convert", "--to", "storage", "--json",
			)
			if code != output.ExitUsage || !strings.Contains(errOut, `"unsafe_url"`) {
				t.Fatalf("expected exit %d unsafe_url, got code=%d out=%q err=%q", output.ExitUsage, code, out, errOut)
			}
		})

		t.Run("explicit_profile_missing_config_file", func(t *testing.T) {
			missingCfg := filepath.Join(tmp, "does-not-exist.yaml")
			code, out, errOut := runCLI(t, missingCfg, tmp, "# Hello\n", nil,
				"wiki", "convert", "--to", "storage", "--profile", "work", "--json",
			)
			if code != output.ExitConfig {
				t.Fatalf("expected exit %d for missing config with --profile, got code=%d out=%q err=%q", output.ExitConfig, code, out, errOut)
			}
		})
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("simulated read failure")
}

func TestReadBoundedInputErrors(t *testing.T) {
	// Stdin read error.
	_, err := readBoundedInput("-", failingReader{}, "stdin")
	var ce *output.CLIError
	if !errors.As(err, &ce) || ce.ExitCode != output.ExitError || ce.Code != "stdin_read_error" {
		t.Fatalf("expected stdin_read_error (exit %d), got %v", output.ExitError, err)
	}

	// Stdin too large.
	_, err = readBoundedInput("-", strings.NewReader(strings.Repeat("a", maxTextInputBytes+1)), "stdin")
	if !errors.As(err, &ce) || ce.ExitCode != output.ExitUsage || ce.Code != "input_too_large" {
		t.Fatalf("expected input_too_large (exit %d), got %v", output.ExitUsage, err)
	}

	// Reading a directory yields file_read_error.
	_, err = readBoundedInput(t.TempDir(), nil, "input")
	if !errors.As(err, &ce) || ce.ExitCode != output.ExitError || ce.Code != "file_read_error" {
		t.Fatalf("expected file_read_error (exit %d), got %v", output.ExitError, err)
	}
}

func jsonIntString(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
