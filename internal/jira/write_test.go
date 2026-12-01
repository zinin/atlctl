package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func TestCoerceFieldValueBySchema(t *testing.T) {
	cases := []struct {
		name string
		meta FieldMeta
		raw  string
		want any
	}{
		{
			name: "string",
			meta: FieldMeta{ID: "summary", Schema: FieldSchema{Type: "string"}},
			raw:  "Fix upload",
			want: "Fix upload",
		},
		{
			name: "number",
			meta: FieldMeta{ID: "customfield_10001", Schema: FieldSchema{Type: "number"}},
			raw:  "3.5",
			want: 3.5,
		},
		{
			name: "date",
			meta: FieldMeta{ID: "duedate", Schema: FieldSchema{Type: "date"}},
			raw:  "2026-12-31",
			want: "2026-12-31",
		},
		{
			name: "user",
			meta: FieldMeta{ID: "assignee", Schema: FieldSchema{Type: "user"}},
			raw:  "ipetrov",
			want: map[string]string{"name": "ipetrov"},
		},
		{
			name: "option canonicalized from allowed values",
			meta: FieldMeta{
				ID:            "customfield_10200",
				Schema:        FieldSchema{Type: "option"},
				AllowedValues: []AllowedValue{{ID: "1", Value: "Staging"}, {ID: "2", Value: "Production"}},
			},
			raw:  "staging",
			want: map[string]string{"value": "Staging"},
		},
		{
			name: "priority object",
			meta: FieldMeta{ID: "priority", Schema: FieldSchema{Type: "priority"}},
			raw:  "Major",
			want: map[string]string{"name": "Major"},
		},
		{
			name: "array of strings",
			meta: FieldMeta{ID: "labels", Schema: FieldSchema{Type: "array", Items: "string"}},
			raw:  "backend, urgent",
			want: []string{"backend", "urgent"},
		},
		{
			name: "array of options",
			meta: FieldMeta{ID: "customfield_10300", Schema: FieldSchema{Type: "array", Items: "option"}},
			raw:  "Alpha, Beta",
			want: []map[string]string{{"value": "Alpha"}, {"value": "Beta"}},
		},
		{
			name: "array of users",
			meta: FieldMeta{ID: "customfield_10301", Schema: FieldSchema{Type: "array", Items: "user"}},
			raw:  "ipetrov, asmirnova",
			want: []map[string]string{{"name": "ipetrov"}, {"name": "asmirnova"}},
		},
		{
			name: "array of components",
			meta: FieldMeta{ID: "components", Schema: FieldSchema{Type: "array", Items: "component"}},
			raw:  "backend, api",
			want: []map[string]string{{"name": "backend"}, {"name": "api"}},
		},
		{
			name: "array of versions",
			meta: FieldMeta{ID: "fixVersions", Schema: FieldSchema{Type: "array", Items: "version"}},
			raw:  "1.4, 1.5",
			want: []map[string]string{{"name": "1.4"}, {"name": "1.5"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CoerceFieldValue(tc.meta, tc.raw)
			if err != nil {
				t.Fatalf("CoerceFieldValue(%q): %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}

	if _, err := CoerceFieldValue(FieldMeta{ID: "n", Schema: FieldSchema{Type: "number"}}, "not-a-num"); output.ExitCodeOf(err) != output.ExitUsage {
		t.Fatalf("invalid number exit code = %d, want %d", output.ExitCodeOf(err), output.ExitUsage)
	}

	vis, err := ParseVisibility("role:Developers")
	if err != nil || vis == nil || vis.Type != "role" || vis.Value != "Developers" {
		t.Fatalf("ParseVisibility(role): vis=%+v err=%v", vis, err)
	}
	if _, err := ParseVisibility("invalid:foo"); output.ExitCodeOf(err) != output.ExitUsage {
		t.Fatalf("invalid visibility exit code = %d, want %d", output.ExitCodeOf(err), output.ExitUsage)
	}
}

func TestCommentIssueTransitionAndLinkWrites(t *testing.T) {
	var seen []struct {
		method string
		path   string
		query  string
		body   map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			if len(b) > 0 {
				_ = json.Unmarshal(b, &body)
			}
		}
		seen = append(seen, struct {
			method string
			path   string
			query  string
			body   map[string]any
		}{r.Method, r.URL.Path, r.URL.RawQuery, body})

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-1/comment":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"30001","body":"hello","author":{"name":"ipetrov","displayName":"Ivan Petrov"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/2/issue/PROJ-1/comment/30001":
			_, _ = w.Write([]byte(`{"id":"30001","body":"updated","author":{"name":"ipetrov","displayName":"Ivan Petrov"}}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/issue/PROJ-1/comment/30001":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"50001","key":"PROJ-99"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/rest/api/2/issue/PROJ-99":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/rest/api/2/issue/PROJ-99":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issue/PROJ-1/transitions":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/2/issueLink":
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)
	ctx := context.Background()

	cm, err := c.AddComment(ctx, "PROJ-1", "hello", &Visibility{Type: "group", Value: "jira-users"})
	if err != nil || cm.ID != "30001" {
		t.Fatalf("AddComment: cm=%+v err=%v", cm, err)
	}
	cm2, err := c.EditComment(ctx, "PROJ-1", "30001", "updated")
	if err != nil || cm2.Body != "updated" {
		t.Fatalf("EditComment: cm=%+v err=%v", cm2, err)
	}
	if err := c.DeleteComment(ctx, "PROJ-1", "30001"); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	key, id, err := c.CreateIssue(ctx, map[string]any{"summary": "New issue"})
	if err != nil || key != "PROJ-99" || id != "50001" {
		t.Fatalf("CreateIssue: key=%q id=%q err=%v", key, id, err)
	}
	if err := c.UpdateIssue(ctx, "PROJ-99", map[string]any{"summary": "Edited"}, map[string]any{"labels": []any{map[string]any{"add": "x"}}}); err != nil {
		t.Fatalf("UpdateIssue: %v", err)
	}
	if err := c.DeleteIssue(ctx, "PROJ-99", true); err != nil {
		t.Fatalf("DeleteIssue: %v", err)
	}
	if err := c.DoTransition(ctx, "PROJ-1", "31", map[string]any{"resolution": map[string]string{"name": "Fixed"}}, "closing"); err != nil {
		t.Fatalf("DoTransition: %v", err)
	}
	if err := c.CreateLink(ctx, "Blocks", "PROJ-1", "PROJ-2", "blocking dep"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	if len(seen) != 8 {
		t.Fatalf("expected 8 HTTP calls, got %d", len(seen))
	}
	// Check visibility in AddComment.
	if vis, ok := seen[0].body["visibility"].(map[string]any); !ok || vis["type"] != "group" || vis["value"] != "jira-users" {
		t.Fatalf("AddComment visibility payload = %#v", seen[0].body)
	}
	// Check deleteSubtasks=true query.
	if seen[5].query != "deleteSubtasks=true" {
		t.Fatalf("DeleteIssue query = %q, want deleteSubtasks=true", seen[5].query)
	}
	// Check transition update.comment.
	upd, ok := seen[6].body["update"].(map[string]any)
	if !ok || upd["comment"] == nil {
		t.Fatalf("DoTransition missing update.comment: %#v", seen[6].body)
	}
	// Check link payload.
	inward := seen[7].body["inwardIssue"].(map[string]any)
	outward := seen[7].body["outwardIssue"].(map[string]any)
	if inward["key"] != "PROJ-1" || outward["key"] != "PROJ-2" {
		t.Fatalf("CreateLink payload = %#v", seen[7].body)
	}
}

func TestUploadAttachmentsSetsContentTypeAndNoCheckHeader(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "screen.png")
	txtPath := filepath.Join(dir, "notes.txt")
	binPath := filepath.Join(dir, "payload.atlctlunknown")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtPath, []byte("log line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte{0x01, 0x02, 0x03}, 0o600); err != nil {
		t.Fatal(err)
	}

	var gotHeader string
	var gotParts []struct {
		field string
		name  string
		ct    string
		data  string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Atlassian-Token")
		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("MultipartReader: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("NextPart: %v", err)
				break
			}
			b, _ := io.ReadAll(part)
			gotParts = append(gotParts, struct {
				field string
				name  string
				ct    string
				data  string
			}{
				field: part.FormName(),
				name:  part.FileName(),
				ct:    part.Header.Get("Content-Type"),
				data:  string(b),
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"id":"10500","filename":"renamed.png","size":12,"mimeType":"image/png","created":"2026-11-30T10:00:00.000+0300"},
			{"id":"10501","filename":"notes.txt","size":9,"mimeType":"text/plain","created":"2026-11-30T10:00:01.000+0300"},
			{"id":"10502","filename":"payload.atlctlunknown","size":3,"mimeType":"application/octet-stream","created":"2026-11-30T10:00:02.000+0300"}
		]`))
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	// Reject directory input.
	if _, err := c.UploadAttachments(context.Background(), "PROJ-1", []UploadFile{{Path: dir}}); output.ExitCodeOf(err) != output.ExitUsage {
		t.Fatalf("directory upload exit code = %d, want %d (err=%v)", output.ExitCodeOf(err), output.ExitUsage, err)
	}

	uploaded, err := c.UploadAttachments(context.Background(), "PROJ-1", []UploadFile{
		{Path: pngPath, Name: "renamed.png"},
		{Path: txtPath},
		{Path: binPath},
	})
	if err != nil {
		t.Fatalf("UploadAttachments: %v", err)
	}
	if gotHeader != "no-check" {
		t.Fatalf("X-Atlassian-Token = %q, want no-check", gotHeader)
	}
	if len(gotParts) != 3 {
		t.Fatalf("parts len = %d, want 3", len(gotParts))
	}
	if gotParts[0].field != "file" || gotParts[0].name != "renamed.png" || gotParts[0].ct != "image/png" {
		t.Fatalf("part 0 = %+v", gotParts[0])
	}
	if gotParts[1].field != "file" || gotParts[1].name != "notes.txt" || gotParts[1].ct != "text/plain" {
		t.Fatalf("part 1 = %+v", gotParts[1])
	}
	if gotParts[2].field != "file" || gotParts[2].name != "payload.atlctlunknown" || gotParts[2].ct != "application/octet-stream" {
		t.Fatalf("part 2 = %+v", gotParts[2])
	}
	if len(uploaded) != 3 || uploaded[0].ID != "10500" || uploaded[1].Filename != "notes.txt" || uploaded[2].ID != "10502" {
		t.Fatalf("uploaded = %+v", uploaded)
	}
}

func TestDeleteAttachmentExpects204(t *testing.T) {
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/rest/api/2/attachment/10500" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
	c := New(hc)

	if err := c.DeleteAttachment(context.Background(), "10500"); err != nil {
		t.Fatalf("DeleteAttachment(204): %v", err)
	}
	status = http.StatusOK
	if err := c.DeleteAttachment(context.Background(), "10500"); err == nil {
		t.Fatal("DeleteAttachment(200) expected error because 204 is required")
	}
}
