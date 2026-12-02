package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/output"
)

func setupStage2ReadJiraEnv(t *testing.T) (cfgPath string, cleanup func()) {
	t.Helper()
	// Build a transitions fixture with 25 allowed values on one field to verify the 20-item text cap.
	var avs []string
	for i := 1; i <= 25; i++ {
		avs = append(avs, fmt.Sprintf(`{"id":"%d","name":"Reason %02d"}`, i, i))
	}
	transitionsJSON := fmt.Sprintf(`{
		"transitions": [
			{"id":"11","name":"Start Progress","to":{"id":"3","name":"In Progress"},"fields":{}},
			{"id":"31","name":"Resolve Issue","to":{"id":"5","name":"Resolved"},"fields":{
				"resolution":{"required":true,"name":"Resolution","schema":{"type":"resolution","system":"resolution"},"allowedValues":[%s]}
			}}
		]
	}`, strings.Join(avs, ","))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/issue/PROJ-123/comment/20001":
			_, _ = w.Write(mustReadTestdata(t, "jira", "comment_rendered.json"))
		case "/rest/api/2/issue/PROJ-123/transitions":
			_, _ = w.Write([]byte(transitionsJSON))
		case "/rest/api/2/issue/createmeta/PROJ/issuetypes":
			_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_types.json"))
		case "/rest/api/2/issue/createmeta/PROJ/issuetypes/10001":
			if r.URL.Query().Get("startAt") == "2" {
				_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_fields_page2.json"))
			} else {
				_, _ = w.Write(mustReadTestdata(t, "jira", "createmeta_fields.json"))
			}
		case "/rest/api/2/issue/PROJ-123/editmeta":
			_, _ = w.Write(mustReadTestdata(t, "jira", "editmeta.json"))
		case "/rest/api/2/field":
			_, _ = w.Write([]byte(`[
				{"id":"customfield_10010","name":"Epic Name","custom":true,"schema":{"type":"string"}},
				{"id":"customfield_10002","name":"Epic","custom":true,"schema":{"type":"string"}},
				{"id":"summary","name":"Summary","custom":false,"schema":{"type":"string"}}
			]`))
		case "/rest/api/2/issueLinkType":
			_, _ = w.Write(mustReadTestdata(t, "jira", "link_types.json"))
		case "/rest/api/2/project/PROJ/components":
			_, _ = w.Write(mustReadTestdata(t, "jira", "components.json"))
		case "/rest/api/2/user/search", "/rest/api/2/user/assignable/search":
			if r.URL.Query().Get("query") != "" {
				t.Errorf("cloud query= parameter must not be sent on DC: %s", r.URL.RawQuery)
			}
			_, _ = w.Write(mustReadTestdata(t, "jira", "users.json"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	tmp := t.TempDir()
	cfgPath = filepath.Join(tmp, "config.yaml")
	cfg := config.Empty(cfgPath)
	cfg.DefaultProfile = "personal"
	cfg.Profiles["personal"] = config.Profile{Jira: srv.URL}
	cfg.ProfileOrder = []string{"personal"}
	cfg.Instances[srv.URL] = config.Instance{Token: config.NewSecret("tok")}
	cfg.InstanceOrder = []string{srv.URL}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	return cfgPath, srv.Close
}

func TestJiraCommentGetRendered(t *testing.T) {
	cfgPath, cleanup := setupStage2ReadJiraEnv(t)
	defer cleanup()
	cwd := t.TempDir()

	code, out, errOut := runCLI(t, cfgPath, cwd, "", nil, "jira", "comment", "get", "PROJ-123", "20001")
	if code != 0 {
		t.Fatalf("comment get exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "*Bold* and {{mono}} text.") || strings.Contains(out, "Rendered HTML:") {
		t.Fatalf("unexpected raw comment output:\n%s", out)
	}

	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "comment", "get", "PROJ-123", "20001", "--rendered")
	if code != 0 {
		t.Fatalf("comment get --rendered exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Rendered HTML:") || !strings.Contains(out, "<p><b>Bold</b> and <tt>mono</tt> text.</p>") {
		t.Fatalf("missing rendered HTML in output:\n%s", out)
	}

	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "comment", "get", "PROJ-123", "20001", "--rendered", "--json")
	if code != 0 {
		t.Fatalf("comment get --rendered --json exit %d: %s", code, errOut)
	}
	var env struct {
		Data struct {
			ID           string `json:"id"`
			RenderedBody string `json:"rendered_body"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if env.Data.ID != "20001" || !strings.Contains(env.Data.RenderedBody, "<b>Bold</b>") {
		t.Fatalf("unexpected JSON comment: %+v", env.Data)
	}
}

func TestJiraTransitionsAndProjectMeta(t *testing.T) {
	cfgPath, cleanup := setupStage2ReadJiraEnv(t)
	defer cleanup()
	cwd := t.TempDir()

	// Text mode: caps allowed values at 20 with "…".
	code, out, errOut := runCLI(t, cfgPath, cwd, "", nil, "jira", "issue", "transitions", "PROJ-123")
	if code != 0 {
		t.Fatalf("transitions exit %d: %s", code, errOut)
	}
	for _, want := range []string{"Start Progress", "Resolve Issue", "Resolution", "required", "Reason 20", "…"} {
		if !strings.Contains(out, want) {
			t.Fatalf("transitions text missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Reason 21") {
		t.Fatalf("transitions text must cap allowed values at 20, got:\n%s", out)
	}

	// JSON mode: includes all 25 allowed values without truncation.
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "issue", "transitions", "PROJ-123", "--json")
	if code != 0 {
		t.Fatalf("transitions --json exit %d: %s", code, errOut)
	}
	var transEnv struct {
		Data struct {
			Items []struct {
				ID     string `json:"id"`
				Fields []struct {
					ID            string `json:"id"`
					AllowedValues []any  `json:"allowed_values"`
				} `json:"fields"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &transEnv); err != nil {
		t.Fatalf("unmarshal transitions: %v", err)
	}
	if len(transEnv.Data.Items) != 2 || len(transEnv.Data.Items[1].Fields[0].AllowedValues) != 25 {
		t.Fatalf("expected 25 allowed values in JSON, got %+v", transEnv.Data)
	}

	// Project meta without --type (issue types).
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "project", "meta", "PROJ")
	if code != 0 {
		t.Fatalf("project meta exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Bug") || !strings.Contains(out, "Sub-task") {
		t.Fatalf("project meta types output:\n%s", out)
	}

	// Project meta with --type Bug (paginated fields).
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "project", "meta", "PROJ", "--type", "Bug")
	if code != 0 {
		t.Fatalf("project meta --type exit %d: %s", code, errOut)
	}
	for _, want := range []string{"summary", "priority", "customfield_10200", "Environment Type", "Staging"} {
		if !strings.Contains(out, want) {
			t.Fatalf("project meta --type missing %q:\n%s", want, out)
		}
	}
}

func TestJiraFieldSearchOptionsLinkTypesComponentsUsers(t *testing.T) {
	cfgPath, cleanup := setupStage2ReadJiraEnv(t)
	defer cleanup()
	cwd := t.TempDir()

	// field search: exact match first + --custom filter.
	code, out, errOut := runCLI(t, cfgPath, cwd, "", nil, "jira", "field", "search", "epic", "--custom")
	if code != 0 {
		t.Fatalf("field search exit %d: %s", code, errOut)
	}
	idxExact := strings.Index(out, "customfield_10002")
	idxSub := strings.Index(out, "customfield_10010")
	if idxExact < 0 || idxSub < 0 || idxExact > idxSub {
		t.Fatalf("exact match customfield_10002 must appear before customfield_10010:\n%s", out)
	}

	// field options validation: missing scope -> code 2; conflicting scope -> code 2.
	code, _, _ = runCLI(t, cfgPath, cwd, "", nil, "jira", "field", "options", "Priority")
	if code != output.ExitUsage {
		t.Fatalf("field options without scope exit %d, want %d", code, output.ExitUsage)
	}
	code, _, _ = runCLI(t, cfgPath, cwd, "", nil, "jira", "field", "options", "Priority", "--project", "PROJ", "--issue", "PROJ-123")
	if code != output.ExitUsage {
		t.Fatalf("field options with both --project and --issue exit %d, want %d", code, output.ExitUsage)
	}
	// field options valid via --project + --type and via --issue.
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "field", "options", "Environment Type", "--project", "PROJ", "--type", "Bug")
	if code != 0 || !strings.Contains(out, "Production") {
		t.Fatalf("field options createmeta exit=%d err=%s out=\n%s", code, errOut, out)
	}
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "field", "options", "customfield_10200", "--issue", "PROJ-123")
	if code != 0 || !strings.Contains(out, "Staging") {
		t.Fatalf("field options editmeta exit=%d err=%s out=\n%s", code, errOut, out)
	}

	// link types.
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "link", "types")
	if code != 0 || !strings.Contains(out, "Blocks") || !strings.Contains(out, "is blocked by") {
		t.Fatalf("link types exit=%d err=%s out=\n%s", code, errOut, out)
	}

	// project components.
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "project", "components", "PROJ")
	if code != 0 || !strings.Contains(out, "backend") || !strings.Contains(out, "Ivan Petrov (ipetrov)") {
		t.Fatalf("project components exit=%d err=%s out=\n%s", code, errOut, out)
	}

	// user search: global, --project, --issue, and conflict validation.
	code, out, errOut = runCLI(t, cfgPath, cwd, "", nil, "jira", "user", "search", "petrov", "--project", "PROJ")
	if code != 0 || !strings.Contains(out, "ipetrov") || !strings.Contains(out, "Ivan Petrov") {
		t.Fatalf("user search exit=%d err=%s out=\n%s", code, errOut, out)
	}
	code, _, _ = runCLI(t, cfgPath, cwd, "", nil, "jira", "user", "search", "petrov", "--project", "PROJ", "--issue", "PROJ-123")
	if code != output.ExitUsage {
		t.Fatalf("user search with both --project and --issue exit %d, want %d", code, output.ExitUsage)
	}
}

func TestJiraRead2RejectsWhitespacePositionalArgs(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfgPath := writeTestConfig(t, srv.URL, false, "tok")
	cwd := t.TempDir()

	for _, args := range [][]string{
		{"jira", "project", "meta", " ", "--profile", "personal"},
		{"jira", "project", "components", " ", "--profile", "personal"},
		{"jira", "comment", "get", "PROJ-1", " ", "--profile", "personal"},
	} {
		code, _, errOut := runCLI(t, cfgPath, cwd, "", nil, args...)
		if code != output.ExitUsage {
			t.Fatalf("%v: exit=%d, want %d (err=%q)", args, code, output.ExitUsage, errOut)
		}
	}
	if hits != 0 {
		t.Fatalf("expected 0 HTTP requests for whitespace positional args, got %d", hits)
	}
}
