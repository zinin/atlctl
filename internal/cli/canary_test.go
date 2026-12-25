package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
)

func TestTokenCanaryStage1(t *testing.T) {
	canary := "atlctl-canary-s1-secret-948271"

	// Normal reads + --debug + --json.
	cfgPath, jiraURL, _, cleanup := setupStage1TestEnv(t, canary)
	defer cleanup()
	tmp := t.TempDir()
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": filepath.Join(tmp, "state"),
	}

	readInvocations := [][]string{
		{"jira", "issue", "get", "PROJ-123", "--debug"},
		{"jira", "issue", "get", "PROJ-123", "--debug", "--json"},
		{"jira", "issue", "history", "PROJ-123", "--debug"},
		{"jira", "issue", "history", "PROJ-123", "--debug", "--json"},
		{"jira", "search", "project = PROJ", "--debug"},
		{"jira", "attachment", "list", "PROJ-123", "--debug"},
		{"jira", "attachment", "download", "PROJ-123", "upload.log", "--dir", filepath.Join(tmp, "dl"), "--debug"},
		{"wiki", "page", "get", "123456", "--debug"},
		{"wiki", "page", "get", "123456", "--debug", "--json"},
		{"wiki", "page", "children", "123456", "--debug"},
		{"wiki", "comment", "list", "123456", "--debug"},
		{"wiki", "search", "--text", "camera", "--debug"},
		{"wiki", "attachment", "list", "123456", "--debug"},
		{"wiki", "attachment", "download", "123456", "notes.txt", "--dir", filepath.Join(tmp, "wiki-dl"), "--debug"},
		{"config", "show"},
		{"profile", "list"},
	}
	for _, args := range readInvocations {
		_, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", args, out, errOut)
		}
	}

	// jira worklog list --debug & --debug --json: assert exit 0, table/JSON content, and zero token leak.
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{
			args: []string{"jira", "worklog", "list", "PROJ-123", "--debug"},
			want: []string{"PROJ-123:", "10421", "Investigated upload timeout.", "Time tracking:"},
		},
		{
			args: []string{"jira", "worklog", "list", "PROJ-123", "--debug", "--json"},
			want: []string{`"id":"10421"`, `"shown_formatted":"1h 30m"`},
		},
	} {
		code, out, errOut := runCLI(t, cfgPath, tmp, "", env, tc.args...)
		if code != 0 {
			t.Fatalf("worklog list canary %v failed (code %d):\nstdout: %s\nstderr: %s", tc.args, code, out, errOut)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Fatalf("worklog list canary %v missing %q:\nstdout: %s", tc.args, w, out)
			}
		}
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", tc.args, out, errOut)
		}
	}

	// Offline wiki convert with explicit --profile loads config.yaml and must never leak tokens.
	for _, args := range [][]string{
		{"wiki", "convert", "--to", "storage", "--profile", "personal", "--debug"},
		{"wiki", "convert", "--to", "storage", "--profile", "personal", "--debug", "--json"},
	} {
		code, out, errOut := runCLI(t, cfgPath, tmp, "# Canary\n\nHello **world**.\n", env, args...)
		if code != 0 {
			t.Fatalf("wiki convert canary %v failed (code %d):\nstdout: %s\nstderr: %s", args, code, out, errOut)
		}
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", args, out, errOut)
		}
	}

	// auth login with --debug and --json must never leak the token.
	loginCfg := filepath.Join(t.TempDir(), "login-config.yaml")
	for _, args := range [][]string{
		{"auth", "login", jiraURL, "--debug"},
		{"auth", "login", jiraURL, "--debug", "--json"},
	} {
		_, out, errOut := runCLI(t, loginCfg, tmp, canary+"\n", env, args...)
		if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
			t.Fatalf("CANARY LEAKED on %v!\nstdout: %s\nstderr: %s", args, out, errOut)
		}
	}

	// Error statuses (400, 401, 403, 404, 409, 500) where server echoes Authorization header in JSON body.
	for _, status := range []int{400, 401, 403, 404, 409, 500} {
		errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"message":"echoed header: %s"}`, r.Header.Get("Authorization"))
		}))
		errCfgPath := filepath.Join(t.TempDir(), "config.yaml")
		cfg := config.Empty(errCfgPath)
		cfg.DefaultProfile = "p"
		cfg.Profiles["p"] = config.Profile{Jira: errSrv.URL, Confluence: errSrv.URL}
		cfg.ProfileOrder = []string{"p"}
		cfg.Instances[errSrv.URL] = config.Instance{Token: config.NewSecret(canary)}
		cfg.InstanceOrder = []string{errSrv.URL}
		_ = cfg.Save()

		for _, args := range [][]string{
			{"jira", "issue", "get", "PROJ-1", "--debug"},
			{"jira", "issue", "get", "PROJ-1", "--debug", "--json"},
			{"jira", "issue", "history", "PROJ-1", "--debug"},
			{"jira", "worklog", "list", "PROJ-1", "--debug"},
			{"jira", "worklog", "list", "PROJ-1", "--debug", "--json"},
			{"wiki", "page", "get", "123456", "--debug"},
			{"wiki", "page", "get", "123456", "--debug", "--json"},
			{"wiki", "comment", "list", "123456", "--debug"},
			{"wiki", "search", "--text", "x", "--debug"},
			{"auth", "login", errSrv.URL, "--debug"},
			{"auth", "status", "--debug"},
			{"doctor", "--debug"},
		} {
			stdin := ""
			if args[0] == "auth" && args[1] == "login" {
				stdin = canary + "\n"
			}
			_, out, errOut := runCLI(t, errCfgPath, tmp, stdin, env, args...)
			if strings.Contains(out, canary) || strings.Contains(errOut, canary) {
				t.Fatalf("CANARY LEAKED on status %d %v!\nstdout: %s\nstderr: %s", status, args, out, errOut)
			}
		}
		errSrv.Close()
	}
}

func TestTokenCanaryStage2WritesAndJournal(t *testing.T) {
	canary := "atlctl-canary-s2-secret-773109"
	bodySecret := "PRIVATE_COMMENT_BODY_MARKER_8812"
	descSecret := "PRIVATE_DESCRIPTION_MARKER_9914"
	worklogCommentSecret := "PRIVATE_WORKLOG_COMMENT_MARKER_7741"
	worklogExistingSecret := "PRIVATE_WORKLOG_EXISTING_MARKER_6639"

	ws := newWriteTestServer(t)
	defer ws.srv.Close()
	ws.worklogComment = worklogExistingSecret
	cfgPath := writeTestConfig(t, ws.srv.URL, false, canary)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": stateDir,
	}

	writeInvocations := [][]string{
		{"jira", "comment", "add", "PROJ-123", "--body", bodySecret, "--yes", "--debug"},
		{"jira", "comment", "add", "PROJ-123", "--body", bodySecret, "--yes", "--debug", "--json"},
		{"jira", "comment", "edit", "PROJ-123", "20001", "--body", bodySecret, "--yes", "--debug", "--json"},
		{"jira", "comment", "delete", "PROJ-123", "20001", "--yes", "--debug", "--json"},
		{"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "Canary test", "--description", descSecret, "--field", "Environment Type=Staging", "--yes", "--debug", "--json"},
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--started", "2026-11-30 10:00", "--comment", worklogCommentSecret, "--yes", "--debug"},
		{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--started", "2026-11-30 10:00", "--comment", worklogCommentSecret, "--yes", "--debug", "--json"},
		{"jira", "worklog", "edit", "PROJ-123", "10421", "--comment", worklogCommentSecret, "--yes", "--debug"},
		{"jira", "worklog", "edit", "PROJ-123", "10421", "--comment", worklogCommentSecret, "--yes", "--debug", "--json"},
		{"jira", "worklog", "delete", "PROJ-123", "10421", "--yes", "--debug"},
		{"jira", "worklog", "delete", "PROJ-123", "10421", "--yes", "--debug", "--json"},
	}
	for _, args := range writeInvocations {
		code, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if code != 0 {
			t.Fatalf("write canary command %v failed (code %d):\nstdout: %s\nstderr: %s", args, code, out, errOut)
		}
		for _, secret := range []string{canary, bodySecret, descSecret, worklogCommentSecret, worklogExistingSecret} {
			if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
				t.Fatalf("SECRET %q LEAKED on %v!\nstdout: %s\nstderr: %s", secret, args, out, errOut)
			}
		}
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal %s: %v", journalPath, err)
	}
	jText := string(rawJournal)
	for _, wantCmd := range []string{
		`"jira comment add"`,
		`"jira issue create"`,
		`"jira worklog add"`,
		`"jira worklog edit"`,
		`"jira worklog delete"`,
	} {
		if !strings.Contains(jText, wantCmd) {
			t.Fatalf("journal missing expected command %s:\n%s", wantCmd, jText)
		}
	}
	for _, secret := range []string{canary, bodySecret, descSecret, worklogCommentSecret, worklogExistingSecret} {
		if strings.Contains(jText, secret) {
			t.Fatalf("SECRET %q LEAKED INTO journal.jsonl!\n%s", secret, jText)
		}
	}

	// Successful attachment upload with --yes --debug --json must not leak file content or token.
	attachSecret := "PRIVATE_ATTACHMENT_CONTENT_MARKER_5521"
	attFile := filepath.Join(tmp, "canary.txt")
	if err := os.WriteFile(attFile, []byte(attachSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	ws.mu.Lock()
	ws.uploadRespJSON = `[{"id":"10699","filename":"canary.txt","size":38,"mimeType":"text/plain"}]`
	ws.mu.Unlock()
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env,
		"jira", "attachment", "upload", "PROJ-123", attFile, "--yes", "--debug", "--json")
	if code != 0 {
		t.Fatalf("attachment upload canary failed (code %d):\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	rawJournal, err = os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("re-read journal: %v", err)
	}
	for _, secret := range []string{canary, attachSecret} {
		if strings.Contains(out, secret) || strings.Contains(errOut, secret) || strings.Contains(string(rawJournal), secret) {
			t.Fatalf("ATTACHMENT SECRET %q LEAKED!\nstdout: %s\nstderr: %s\njournal: %s", secret, out, errOut, string(rawJournal))
		}
	}

	// Failed --yes writes (HTTP 400 and HTTP 500) must never leak PAT or body/description markers
	// and must record "result":"error" entries in journal.jsonl.
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		fws := newWriteTestServer(t)
		fws.failWriteStatus = status
		fws.worklogComment = worklogExistingSecret
		fws.editMetaJSON = `{
			"fields": {
				"summary": {"required":false,"name":"Summary","schema":{"type":"string","system":"summary"},"operations":["set"]},
				"description": {"required":false,"name":"Description","schema":{"type":"string","system":"description"},"operations":["set"]}
			}
		}`
		fCfg := writeTestConfig(t, fws.srv.URL, false, canary)
		fTmp := t.TempDir()
		fState := filepath.Join(fTmp, "state")
		fEnv := map[string]string{
			"XDG_CACHE_HOME": filepath.Join(fTmp, "cache"),
			"XDG_STATE_HOME": fState,
		}

		failedInvocations := [][]string{
			{"jira", "comment", "add", "PROJ-123", "--body", bodySecret, "--yes", "--debug"},
			{"jira", "comment", "add", "PROJ-123", "--body", bodySecret, "--yes", "--debug", "--json"},
			{"jira", "comment", "edit", "PROJ-123", "20001", "--body", bodySecret, "--yes", "--debug"},
			{"jira", "comment", "edit", "PROJ-123", "20001", "--body", bodySecret, "--yes", "--debug", "--json"},
			{"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "Fail canary", "--description", descSecret, "--field", "Environment Type=Staging", "--yes", "--debug"},
			{"jira", "issue", "create", "--project", "PROJ", "--type", "Bug", "--summary", "Fail canary", "--description", descSecret, "--field", "Environment Type=Staging", "--yes", "--debug", "--json"},
			{"jira", "issue", "update", "PROJ-123", "--description", descSecret, "--yes", "--debug"},
			{"jira", "issue", "update", "PROJ-123", "--description", descSecret, "--yes", "--debug", "--json"},
			{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--started", "2026-11-30 10:00", "--comment", worklogCommentSecret, "--yes", "--debug"},
			{"jira", "worklog", "add", "PROJ-123", "--time", "30m", "--started", "2026-11-30 10:00", "--comment", worklogCommentSecret, "--yes", "--debug", "--json"},
			{"jira", "worklog", "edit", "PROJ-123", "10421", "--comment", worklogCommentSecret, "--yes", "--debug"},
			{"jira", "worklog", "edit", "PROJ-123", "10421", "--comment", worklogCommentSecret, "--yes", "--debug", "--json"},
			{"jira", "worklog", "delete", "PROJ-123", "10421", "--yes", "--debug"},
			{"jira", "worklog", "delete", "PROJ-123", "10421", "--yes", "--debug", "--json"},
		}
		for _, args := range failedInvocations {
			fCode, fOut, fErr := runCLI(t, fCfg, fTmp, "", fEnv, args...)
			if fCode == 0 {
				t.Fatalf("status %d %v unexpectedly succeeded:\nstdout: %s\nstderr: %s", status, args, fOut, fErr)
			}
			for _, secret := range []string{canary, bodySecret, descSecret, worklogCommentSecret, worklogExistingSecret} {
				if strings.Contains(fOut, secret) || strings.Contains(fErr, secret) {
					t.Fatalf("SECRET %q LEAKED on failed status %d %v!\nstdout: %s\nstderr: %s", secret, status, args, fOut, fErr)
				}
			}
		}
		fws.srv.Close()

		fJournalPath := filepath.Join(fState, "atlctl", "journal.jsonl")
		fRawJournal, err := os.ReadFile(fJournalPath)
		if err != nil {
			t.Fatalf("status %d read journal %s: %v", status, fJournalPath, err)
		}
		fJText := string(fRawJournal)
		for _, secret := range []string{canary, bodySecret, descSecret, worklogCommentSecret, worklogExistingSecret} {
			if strings.Contains(fJText, secret) {
				t.Fatalf("SECRET %q LEAKED INTO failed status %d journal.jsonl!\n%s", secret, status, fJText)
			}
		}
		if gotErrEntries := strings.Count(fJText, `"result":"error"`); gotErrEntries != len(failedInvocations) {
			t.Fatalf("status %d: expected %d error journal entries, got %d:\n%s", status, len(failedInvocations), gotErrEntries, fJText)
		}
	}
}

func TestTokenCanaryStage3WikiWrites(t *testing.T) {
	canary := "atlctl-canary-s3-secret-551903"
	pageSecret := "PRIVATE_WIKI_PAGE_BODY_MARKER_4421"
	commentSecret := "PRIVATE_WIKI_COMMENT_MARKER_6632"
	attSecret := "PRIVATE_WIKI_ATTACHMENT_MARKER_7743"

	ws := newWikiWriteTestServer(t)
	defer ws.srv.Close()
	cfgPath := writeWikiTestConfig(t, ws.srv.URL, false, canary)
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	env := map[string]string{
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"),
		"XDG_STATE_HOME": stateDir,
	}

	mdFile := filepath.Join(tmp, "secret.md")
	_ = os.WriteFile(mdFile, []byte("# Secret\n\n"+pageSecret+"\n"), 0o600)
	attFile := filepath.Join(tmp, "new.txt")
	_ = os.WriteFile(attFile, []byte(attSecret), 0o600)

	invocations := [][]string{
		{"wiki", "page", "create", "--space", "DEV", "--title", "Canary Page", "--body-file", mdFile, "--yes", "--debug", "--json"},
		{"wiki", "page", "update", "100", "--base-version", "5", "--body-file", mdFile, "--yes", "--debug", "--json"},
		{"wiki", "comment", "add", "100", "--body", commentSecret, "--yes", "--debug", "--json"},
		{"wiki", "attachment", "upload", "100", attFile, "--yes", "--debug", "--json"},
	}
	for _, args := range invocations {
		code, out, errOut := runCLI(t, cfgPath, tmp, "", env, args...)
		if code != 0 {
			t.Fatalf("wiki write canary %v failed (code %d):\nstdout: %s\nstderr: %s", args, code, out, errOut)
		}
		for _, secret := range []string{canary, pageSecret, commentSecret, attSecret} {
			if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
				t.Fatalf("WIKI SECRET %q LEAKED on %v!\nstdout: %s\nstderr: %s", secret, args, out, errOut)
			}
		}
	}

	// After the update above bumped page 100 to version 6, run --replace-body on a non-editable page with a toc macro.
	ws.mu.Lock()
	ws.pageStorage = `<p><ac:structured-macro ac:name="toc"/></p><p>Old body</p>`
	ws.mu.Unlock()
	replaceArgs := []string{"wiki", "page", "update", "100", "--base-version", "6", "--body-file", mdFile, "--replace-body", "--yes", "--debug", "--json"}
	code, out, errOut := runCLI(t, cfgPath, tmp, "", env, replaceArgs...)
	if code != 0 {
		t.Fatalf("wiki write canary %v failed (code %d):\nstdout: %s\nstderr: %s", replaceArgs, code, out, errOut)
	}
	for _, secret := range []string{canary, pageSecret, commentSecret, attSecret} {
		if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
			t.Fatalf("WIKI SECRET %q LEAKED on %v!\nstdout: %s\nstderr: %s", secret, replaceArgs, out, errOut)
		}
	}

	journalPath := filepath.Join(stateDir, "atlctl", "journal.jsonl")
	rawJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("read journal %s: %v", journalPath, err)
	}
	jText := string(rawJournal)
	if !strings.Contains(jText, `"wiki page create"`) || !strings.Contains(jText, `"wiki page update"`) || !strings.Contains(jText, `"replace_body":true`) {
		t.Fatalf("journal missing expected wiki commands or replace_body detail:\n%s", jText)
	}
	for _, secret := range []string{canary, pageSecret, commentSecret, attSecret} {
		if strings.Contains(jText, secret) {
			t.Fatalf("WIKI SECRET %q LEAKED INTO journal.jsonl!\n%s", secret, jText)
		}
	}

	// Failed --yes wiki writes (HTTP 400 and HTTP 500 echoing Authorization header)
	// must never leak PAT or body secrets and must journal "result":"error".
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		fws := newWikiWriteTestServer(t)
		fws.failWriteStatus = status
		fCfg := writeWikiTestConfig(t, fws.srv.URL, false, canary)
		fTmp := t.TempDir()
		fState := filepath.Join(fTmp, "state")
		fEnv := map[string]string{
			"XDG_CACHE_HOME": filepath.Join(fTmp, "cache"),
			"XDG_STATE_HOME": fState,
		}
		fMD := filepath.Join(fTmp, "secret.md")
		_ = os.WriteFile(fMD, []byte("# Secret\n\n"+pageSecret+"\n"), 0o600)

		failedInvocations := [][]string{
			{"wiki", "page", "create", "--space", "DEV", "--title", "Fail Canary", "--body-file", fMD, "--yes", "--debug"},
			{"wiki", "page", "create", "--space", "DEV", "--title", "Fail Canary", "--body-file", fMD, "--yes", "--debug", "--json"},
			{"wiki", "page", "update", "100", "--base-version", "5", "--body-file", fMD, "--yes", "--debug"},
			{"wiki", "comment", "add", "100", "--body", commentSecret, "--yes", "--debug", "--json"},
		}
		for _, args := range failedInvocations {
			fCode, fOut, fErr := runCLI(t, fCfg, fTmp, "", fEnv, args...)
			if fCode == 0 {
				t.Fatalf("wiki status %d %v unexpectedly succeeded:\nstdout: %s\nstderr: %s", status, args, fOut, fErr)
			}
			for _, secret := range []string{canary, pageSecret, commentSecret} {
				if strings.Contains(fOut, secret) || strings.Contains(fErr, secret) {
					t.Fatalf("WIKI SECRET %q LEAKED on failed status %d %v!\nstdout: %s\nstderr: %s", secret, status, args, fOut, fErr)
				}
			}
		}
		fws.srv.Close()

		fJournalPath := filepath.Join(fState, "atlctl", "journal.jsonl")
		fRawJournal, err := os.ReadFile(fJournalPath)
		if err != nil {
			t.Fatalf("wiki status %d read journal %s: %v", status, fJournalPath, err)
		}
		fJText := string(fRawJournal)
		for _, secret := range []string{canary, pageSecret, commentSecret} {
			if strings.Contains(fJText, secret) {
				t.Fatalf("WIKI SECRET %q LEAKED INTO failed status %d journal.jsonl!\n%s", secret, status, fJText)
			}
		}
		if gotErrEntries := strings.Count(fJText, `"result":"error"`); gotErrEntries != len(failedInvocations) {
			t.Fatalf("wiki status %d: expected %d error journal entries, got %d:\n%s", status, len(failedInvocations), gotErrEntries, fJText)
		}
	}
}
