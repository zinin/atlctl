package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func TestGetCommentRenderedAndTransitions(t *testing.T) {
	var commentExpand, transExpand string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/issue/PROJ-123/comment/20001":
			commentExpand = r.URL.Query().Get("expand")
			_, _ = w.Write(readFixture(t, "comment_rendered.json"))
		case "/rest/api/2/issue/PROJ-123/transitions":
			transExpand = r.URL.Query().Get("expand")
			_, _ = w.Write(readFixture(t, "transitions.json"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	cm, err := c.GetComment(context.Background(), "PROJ-123", "20001", true)
	if err != nil {
		t.Fatalf("GetComment: %v", err)
	}
	if commentExpand != "renderedBody" {
		t.Fatalf("comment expand = %q, want renderedBody", commentExpand)
	}
	if cm.ID != "20001" || cm.Author == nil || cm.Author.Username != "ipetrov" || cm.RenderedBody != "<p><b>Bold</b> and <tt>mono</tt> text.</p>" {
		t.Fatalf("unexpected comment: %+v", cm)
	}
	if cm.Visibility == nil || cm.Visibility.Type != "role" || cm.Visibility.Value != "Developers" {
		t.Fatalf("unexpected visibility: %+v", cm.Visibility)
	}

	transitions, err := c.GetTransitions(context.Background(), "PROJ-123")
	if err != nil {
		t.Fatalf("GetTransitions: %v", err)
	}
	if transExpand != "transitions.fields" {
		t.Fatalf("transitions expand = %q, want transitions.fields", transExpand)
	}
	if len(transitions) != 2 {
		t.Fatalf("len(transitions) = %d, want 2", len(transitions))
	}
	if transitions[0].ID != "11" || transitions[0].ToStatus != "In Progress" {
		t.Fatalf("unexpected first transition: %+v", transitions[0])
	}
	res := transitions[1]
	if res.ID != "31" || res.Name != "Resolve Issue" || len(res.Fields) != 2 {
		t.Fatalf("unexpected second transition: %+v", res)
	}
	// Required fields should be cleanly represented with allowed values.
	var foundRes, foundEnv bool
	for _, f := range res.Fields {
		if f.ID == "resolution" && f.Required && len(f.AllowedValues) == 2 && f.AllowedValues[0].Display() == "Fixed" {
			foundRes = true
		}
		if f.ID == "customfield_10200" && !f.Required && len(f.AllowedValues) == 2 && f.AllowedValues[0].Display() == "Staging" {
			foundEnv = true
		}
	}
	if !foundRes || !foundEnv {
		t.Fatalf("transition fields not parsed as expected: %+v", res.Fields)
	}
}

func TestCreateMetaPaginationEditMetaAndFieldOptions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/issue/createmeta/PROJ/issuetypes":
			_, _ = w.Write(readFixture(t, "createmeta_types.json"))
		case "/rest/api/2/issue/createmeta/PROJ/issuetypes/10001":
			if r.URL.Query().Get("startAt") == "2" {
				_, _ = w.Write(readFixture(t, "createmeta_fields_page2.json"))
			} else {
				_, _ = w.Write(readFixture(t, "createmeta_fields.json"))
			}
		case "/rest/api/2/issue/PROJ-123/editmeta":
			_, _ = w.Write(readFixture(t, "editmeta.json"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	types, err := c.CreateMetaIssueTypes(context.Background(), "PROJ")
	if err != nil {
		t.Fatalf("CreateMetaIssueTypes: %v", err)
	}
	if len(types) != 3 || types[0].Name != "Bug" || !types[2].Subtask {
		t.Fatalf("unexpected issue types: %+v", types)
	}

	fields, err := c.CreateMetaFields(context.Background(), "PROJ", "10001")
	if err != nil {
		t.Fatalf("CreateMetaFields: %v", err)
	}
	if len(fields) != 3 {
		t.Fatalf("paginated createmeta fields len = %d, want 3: %+v", len(fields), fields)
	}

	// Lookup field options via createmeta by exact name (case-insensitive).
	optMeta, err := c.GetFieldOptions(context.Background(), "environment type", "PROJ", "bug", "")
	if err != nil {
		t.Fatalf("GetFieldOptions(createmeta): %v", err)
	}
	if optMeta.ID != "customfield_10200" || len(optMeta.AllowedValues) != 2 || optMeta.AllowedValues[1].Display() != "Production" {
		t.Fatalf("unexpected createmeta field options: %+v", optMeta)
	}

	// Lookup field options via editmeta by ID.
	editMeta, err := c.GetEditMeta(context.Background(), "PROJ-123")
	if err != nil {
		t.Fatalf("GetEditMeta: %v", err)
	}
	if len(editMeta) != 3 || editMeta["customfield_10200"].Name != "Environment Type" {
		t.Fatalf("unexpected editmeta: %+v", editMeta)
	}
	optEdit, err := c.GetFieldOptions(context.Background(), "customfield_10200", "", "", "PROJ-123")
	if err != nil {
		t.Fatalf("GetFieldOptions(editmeta): %v", err)
	}
	if optEdit.Name != "Environment Type" || len(optEdit.AllowedValues) != 2 {
		t.Fatalf("unexpected editmeta field options: %+v", optEdit)
	}

	// Missing field -> ExitNotFound (4).
	if _, err := c.GetFieldOptions(context.Background(), "No Such Field", "", "", "PROJ-123"); output.ExitCodeOf(err) != output.ExitNotFound {
		t.Fatalf("missing field exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitNotFound, err)
	}
}

func TestSearchFieldsExactMatchFirstAndCustomFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/field" {
			_, _ = w.Write([]byte(`[
				{"id":"customfield_10010","name":"Epic Name","custom":true,"schema":{"type":"string"}},
				{"id":"customfield_10002","name":"Epic","custom":true,"schema":{"type":"string"}},
				{"id":"epic_builtin","name":"Epic Builtin","custom":false,"schema":{"type":"string"}},
				{"id":"summary","name":"Summary","custom":false,"schema":{"type":"string"}}
			]`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	all, err := c.SearchFields(context.Background(), "epic", false)
	if err != nil {
		t.Fatalf("SearchFields: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("len = %d, want 3: %+v", len(all), all)
	}
	if all[0].Name != "Epic" {
		t.Fatalf("exact match must come first, got %q", all[0].Name)
	}

	customOnly, err := c.SearchFields(context.Background(), "epic", true)
	if err != nil {
		t.Fatalf("SearchFields(custom): %v", err)
	}
	if len(customOnly) != 2 {
		t.Fatalf("customOnly len = %d, want 2: %+v", len(customOnly), customOnly)
	}
	for _, f := range customOnly {
		if !f.Custom {
			t.Fatalf("non-custom field returned with customOnly=true: %+v", f)
		}
	}
}

func TestSearchUsersUsesUsernameParamForDC(t *testing.T) {
	var seenPaths []string
	var seenQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("query") != "" {
			t.Errorf("Jira DC must NEVER use cloud query= param, got %s", r.URL.RawQuery)
		}
		seenPaths = append(seenPaths, r.URL.Path)
		seenQueries = append(seenQueries, r.URL.RawQuery)
		_, _ = w.Write(readFixture(t, "users.json"))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	u1, err := c.SearchUsers(context.Background(), "petrov", "PROJ", "")
	if err != nil || len(u1) != 2 || u1[0].Username != "ipetrov" {
		t.Fatalf("SearchUsers(project): err=%v users=%+v", err, u1)
	}
	if _, err := c.SearchUsers(context.Background(), "petrov", "", "PROJ-123"); err != nil {
		t.Fatalf("SearchUsers(issue): %v", err)
	}
	if _, err := c.SearchUsers(context.Background(), "petrov", "", ""); err != nil {
		t.Fatalf("SearchUsers(global): %v", err)
	}

	wantPaths := []string{
		"/rest/api/2/user/assignable/search",
		"/rest/api/2/user/assignable/search",
		"/rest/api/2/user/search",
	}
	wantQueries := []string{
		"project=PROJ&username=petrov",
		"issueKey=PROJ-123&username=petrov",
		"username=petrov",
	}
	for i := range wantPaths {
		if seenPaths[i] != wantPaths[i] || seenQueries[i] != wantQueries[i] {
			t.Fatalf("call %d: got %s?%s, want %s?%s", i, seenPaths[i], seenQueries[i], wantPaths[i], wantQueries[i])
		}
	}
}

func TestLinkTypesComponentsAndPermissions(t *testing.T) {
	var permQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/2/issueLinkType":
			_, _ = w.Write(readFixture(t, "link_types.json"))
		case "/rest/api/2/project/PROJ/components":
			_, _ = w.Write(readFixture(t, "components.json"))
		case "/rest/api/2/mypermissions":
			permQuery = r.URL.RawQuery
			_, _ = w.Write(readFixture(t, "permissions.json"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	lt, err := c.GetLinkTypes(context.Background())
	if err != nil || len(lt) != 2 || lt[0].Name != "Blocks" || lt[0].Outward != "blocks" || lt[0].Inward != "is blocked by" {
		t.Fatalf("GetLinkTypes: err=%v lt=%+v", err, lt)
	}

	comps, err := c.GetComponents(context.Background(), "PROJ")
	if err != nil || len(comps) != 2 || comps[0].Lead == nil || comps[0].Lead.Username != "ipetrov" || comps[1].Lead != nil {
		t.Fatalf("GetComponents: err=%v comps=%+v", err, comps)
	}

	var _ func(context.Context, string, ...string) (Permissions, error) = c.MyPermissions
	var _ func(context.Context, string, ...string) (Permissions, error) = c.MyIssuePermissions

	var perms Permissions
	perms, err = c.MyPermissions(context.Background(), "PROJ", "DELETE_ISSUES", "EDIT_ISSUES")
	if err != nil {
		t.Fatalf("MyPermissions: %v", err)
	}
	if permQuery != "permissions=DELETE_ISSUES%2CEDIT_ISSUES&projectKey=PROJ" {
		t.Fatalf("permQuery = %q", permQuery)
	}
	if !perms["DELETE_ISSUES"] || perms["EDIT_ISSUES"] {
		t.Fatalf("unexpected perms map: %+v", perms)
	}

	var issuePerms Permissions
	issuePerms, err = c.MyIssuePermissions(context.Background(), "PROJ-123", "DELETE_ISSUES", "DELETE_ISSUE")
	if err != nil {
		t.Fatalf("MyIssuePermissions: %v", err)
	}
	if permQuery != "issueKey=PROJ-123&permissions=DELETE_ISSUES%2CDELETE_ISSUE" {
		t.Fatalf("issue permQuery = %q", permQuery)
	}
	if !issuePerms["DELETE_ISSUES"] {
		t.Fatalf("unexpected issue perms map: %+v", issuePerms)
	}
}

func TestTransitionHasDefaultValueMetaJSONKeysAndFieldOptionsMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/issue/PROJ-123/transitions" {
			_, _ = w.Write([]byte(`{
				"transitions": [{
					"id": "31",
					"name": "Resolve Issue",
					"to": {"id": "5", "name": "Resolved"},
					"fields": {
						"resolution": {
							"required": true,
							"hasDefaultValue": true,
							"name": "Resolution",
							"schema": {"type": "resolution", "system": "resolution"}
						},
						"customfield_10200": {
							"required": true,
							"hasDefaultValue": false,
							"name": "Environment Type",
							"schema": {"type": "option"}
						}
					}
				}]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	// 1. TransitionField carries HasDefaultValue and serializes has_default_value.
	trs, err := c.GetTransitions(context.Background(), "PROJ-123")
	if err != nil {
		t.Fatalf("GetTransitions: %v", err)
	}
	if len(trs) != 1 || len(trs[0].Fields) != 2 {
		t.Fatalf("unexpected transitions: %+v", trs)
	}
	byID := map[string]TransitionField{}
	for _, f := range trs[0].Fields {
		byID[f.ID] = f
	}
	if !byID["resolution"].HasDefaultValue || byID["customfield_10200"].HasDefaultValue {
		t.Fatalf("HasDefaultValue mismatch: %+v", byID)
	}
	tfJSON, err := json.Marshal(byID["customfield_10200"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tfJSON), `"has_default_value":false`) {
		t.Fatalf("expected has_default_value key in TransitionField JSON, got %s", tfJSON)
	}

	// 2. IssueTypeMeta, FieldMeta, and Component preserve empty keys (no omitempty).
	itJSON, _ := json.Marshal(IssueTypeMeta{ID: "1", Name: "Task"})
	if !strings.Contains(string(itJSON), `"description":""`) {
		t.Fatalf("IssueTypeMeta missing description key: %s", itJSON)
	}
	fmJSON, _ := json.Marshal((rawFieldMeta{FieldID: "f1", Name: "F1"}).toFieldMeta(""))
	if !strings.Contains(string(fmJSON), `"operations":[]`) {
		t.Fatalf("FieldMeta missing operations:[] key: %s", fmJSON)
	}
	compJSON, _ := json.Marshal(Component{ID: "1", Name: "api"})
	if !strings.Contains(string(compJSON), `"description":""`) || !strings.Contains(string(compJSON), `"lead":null`) {
		t.Fatalf("Component missing description or lead keys: %s", compJSON)
	}

	// 3. GetFieldOptions invalid_usage message must not mention CLI flags.
	_, err = c.GetFieldOptions(context.Background(), "Priority", "", "", "")
	if output.ExitCodeOf(err) != output.ExitUsage {
		t.Fatalf("GetFieldOptions invalid usage exit=%d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitUsage, err)
	}
	if strings.Contains(err.Error(), "--") {
		t.Fatalf("GetFieldOptions domain error must not name CLI flags, got %q", err.Error())
	}
}
