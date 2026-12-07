package confluence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zinin/atlctl/internal/config"
	"github.com/zinin/atlctl/internal/httpx"
	"github.com/zinin/atlctl/internal/output"
)

func TestValidateNewSpaceKey(t *testing.T) {
	valid := []string{
		"A",
		"DEV",
		"ds",
		"Space123",
		strings.Repeat("a", 255),
	}
	for _, key := range valid {
		if err := ValidateNewSpaceKey(key); err != nil {
			t.Errorf("ValidateNewSpaceKey(%q) = %v, want nil", key, err)
		}
	}

	invalid := []string{
		"",
		"~user",
		"DEV-1",
		"DEV_1",
		"DEV.1",
		"DEV 1",
		"ТЕСТ",
		strings.Repeat("A", 256),
	}
	for _, key := range invalid {
		err := ValidateNewSpaceKey(key)
		if err == nil {
			t.Errorf("ValidateNewSpaceKey(%q) = nil, want error", key)
			continue
		}
		if got := output.ExitCodeOf(err); got != output.ExitUsage {
			t.Errorf("ValidateNewSpaceKey(%q) exit code = %d, want %d", key, got, output.ExitUsage)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "invalid_space_key" {
			t.Errorf("ValidateNewSpaceKey(%q) error code = %v, want invalid_space_key", key, err)
			continue
		}
		if strings.Contains(ce.Message, "--") || strings.Contains(ce.Message, "atlctl") ||
			strings.Contains(ce.Hint, "--") || strings.Contains(ce.Hint, "atlctl") {
			t.Errorf("ValidateNewSpaceKey(%q) domain error references CLI flags/commands: msg=%q hint=%q", key, ce.Message, ce.Hint)
		}
	}
}

func TestListSpacesFiltersAndPagination(t *testing.T) {
	t.Run("filters_and_multipage_to_end", func(t *testing.T) {
		var starts []string
		var limits []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/rest/api/space" {
				t.Errorf("unexpected path %q", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			q := r.URL.Query()
			if q.Get("type") != "global" || q.Get("status") != "current" || q.Get("expand") != "homepage,status" {
				t.Errorf("unexpected query params: %s", r.URL.RawQuery)
			}
			st := q.Get("start")
			starts = append(starts, st)
			limits = append(limits, q.Get("limit"))
			w.Header().Set("Content-Type", "application/json")
			switch st {
			case "0":
				_, _ = w.Write([]byte(`{
					"results": [
						{"id": 101, "key": "DEV", "name": "Development", "type": "global", "status": "current", "homepage": {"id": "1001", "title": "Dev Home"}, "_links": {"webui": "/display/DEV"}},
						{"id": 102, "key": "OPS", "name": "Operations", "type": "global", "status": "current", "homepage": {}, "_expandable": {"homepage": "/rest/api/content/1002"}, "_links": {"webui": "/display/OPS"}}
					],
					"_links": {"next": "/rest/api/space?start=2&limit=2"}
				}`))
			case "2":
				_, _ = w.Write([]byte(`{
					"results": [
						{"id": 103, "key": "QA", "name": "Quality", "type": "global", "status": "current", "_links": {"webui": "/display/QA"}},
						{"id": 104, "key": "DOC", "name": "Docs", "type": "global", "status": "current", "homepage": {"id": "1004", "title": "Docs Home"}}
					],
					"_links": {"next": "/rest/api/space?start=4&limit=2"}
				}`))
			case "4":
				_, _ = w.Write([]byte(`{
					"results": [
						{"id": 105, "key": "SEC", "name": "Security", "type": "global", "status": "current", "homepage": {"id": "1005", "title": "Sec Home"}, "_links": {"webui": "/display/SEC"}}
					],
					"_links": {}
				}`))
			default:
				t.Errorf("unexpected start %q", st)
				w.WriteHeader(http.StatusBadRequest)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)
		c.spacesPageSize = 2

		spaces, more, err := c.ListSpaces(context.Background(), ListSpacesOptions{
			Type:   "global",
			Status: "current",
		})
		if err != nil {
			t.Fatalf("ListSpaces: %v", err)
		}
		if more {
			t.Fatalf("expected more=false, got true")
		}
		if len(spaces) != 5 {
			t.Fatalf("len(spaces) = %d, want 5: %+v", len(spaces), spaces)
		}
		if strings.Join(starts, ",") != "0,2,4" || strings.Join(limits, ",") != "2,2,2" {
			t.Fatalf("pagination calls starts=%v limits=%v", starts, limits)
		}
		if spaces[0].ID != 101 || spaces[0].Key != "DEV" || spaces[0].Homepage == nil || spaces[0].Homepage.ID != "1001" || spaces[0].Homepage.Title != "Dev Home" || spaces[0].URL != srv.URL+"/display/DEV" {
			t.Errorf("unexpected spaces[0]: %+v", spaces[0])
		}
		if spaces[1].Homepage == nil || spaces[1].Homepage.ID != "1002" || spaces[1].Homepage.Title != "" {
			t.Errorf("expected expandable homepage fallback for OPS, got %+v", spaces[1].Homepage)
		}
		if spaces[2].Homepage != nil {
			t.Errorf("expected nil homepage for QA, got %+v", spaces[2].Homepage)
		}
		if b, err := json.Marshal(spaces[2]); err != nil || !strings.Contains(string(b), `"homepage":null`) {
			t.Errorf("expected QA JSON to contain homepage:null, got %q err=%v", string(b), err)
		}
		if spaces[3].URL != srv.URL+"/display/DOC" {
			t.Errorf("expected fallback URL for DOC, got %q", spaces[3].URL)
		}
	})

	t.Run("limit_truncation_returns_more_true", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Query().Get("start") {
			case "0":
				_, _ = w.Write([]byte(`{
					"results": [
						{"key": "S1", "name": "Space 1", "type": "global", "status": "current"},
						{"key": "S2", "name": "Space 2", "type": "global", "status": "current"}
					],
					"_links": {"next": "/rest/api/space?start=2&limit=2"}
				}`))
			case "2":
				if r.URL.Query().Get("limit") != "1" {
					t.Errorf("page 2 limit = %q, want 1", r.URL.Query().Get("limit"))
				}
				_, _ = w.Write([]byte(`{
					"results": [
						{"key": "S3", "name": "Space 3", "type": "global", "status": "current"}
					],
					"_links": {"next": "/rest/api/space?start=3&limit=1"}
				}`))
			default:
				t.Errorf("unexpected start %q", r.URL.Query().Get("start"))
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)
		c.spacesPageSize = 2

		spaces, more, err := c.ListSpaces(context.Background(), ListSpacesOptions{Limit: 3})
		if err != nil {
			t.Fatalf("ListSpaces: %v", err)
		}
		if calls != 2 || len(spaces) != 3 || !more {
			t.Fatalf("got calls=%d len=%d more=%v, want calls=2 len=3 more=true", calls, len(spaces), more)
		}
	})

	t.Run("short_server_chunk_with_next_link", func(t *testing.T) {
		var starts []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			st := r.URL.Query().Get("start")
			starts = append(starts, st)
			w.Header().Set("Content-Type", "application/json")
			switch st {
			case "0":
				if r.URL.Query().Get("limit") != "50" {
					t.Errorf("page 1 limit = %q, want 50", r.URL.Query().Get("limit"))
				}
				_, _ = w.Write([]byte(`{
					"results": [
						{"key": "A", "name": "A", "type": "global", "status": "current"},
						{"key": "B", "name": "B", "type": "global", "status": "current"}
					],
					"_links": {"next": "/rest/api/space?start=2&limit=2"}
				}`))
			case "2":
				_, _ = w.Write([]byte(`{
					"results": [
						{"key": "C", "name": "C", "type": "global", "status": "current"},
						{"key": "D", "name": "D", "type": "global", "status": "current"}
					],
					"_links": {}
				}`))
			default:
				t.Errorf("unexpected start %q", st)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		spaces, more, err := c.ListSpaces(context.Background(), ListSpacesOptions{Limit: 50})
		if err != nil {
			t.Fatalf("ListSpaces: %v", err)
		}
		if strings.Join(starts, ",") != "0,2" {
			t.Fatalf("starts = %v, want [0 2]", starts)
		}
		if len(spaces) != 4 || more {
			t.Fatalf("got len=%d more=%v, want len=4 more=false", len(spaces), more)
		}
	})

	t.Run("mid_page_trim_without_next_link", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"results": [
					{"key": "A", "name": "A", "type": "global", "status": "current"},
					{"key": "B", "name": "B", "type": "global", "status": "current"},
					{"key": "C", "name": "C", "type": "global", "status": "current"}
				],
				"_links": {}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		spaces, more, err := c.ListSpaces(context.Background(), ListSpacesOptions{Limit: 2})
		if err != nil {
			t.Fatalf("ListSpaces: %v", err)
		}
		if len(spaces) != 2 || !more {
			t.Fatalf("got len=%d more=%v, want len=2 more=true", len(spaces), more)
		}
		if spaces[0].Key != "A" || spaces[1].Key != "B" {
			t.Errorf("unexpected items: %+v", spaces)
		}
	})

	t.Run("empty_page_with_stuck_next_link", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[],"_links":{"next":"/rest/api/space?start=0"}}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		spaces, more, err := c.ListSpaces(context.Background(), ListSpacesOptions{})
		if err != nil {
			t.Fatalf("ListSpaces: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1", hits.Load())
		}
		if spaces == nil || len(spaces) != 0 || more {
			t.Fatalf("got spaces=%#v more=%v, want non-nil empty slice and more=false", spaces, more)
		}
		rawJSON, err := json.Marshal(spaces)
		if err != nil || string(rawJSON) != "[]" {
			t.Fatalf("marshaled empty spaces = %q err=%v, want []", string(rawJSON), err)
		}
	})

	t.Run("all_true_fetches_past_default_50", func(t *testing.T) {
		const total = 65
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Has("type") || q.Has("status") {
				t.Errorf("expected no type/status params when unset, got %s", r.URL.RawQuery)
			}
			st, _ := strconv.Atoi(q.Get("start"))
			lim, _ := strconv.Atoi(q.Get("limit"))
			end := st + lim
			if end > total {
				end = total
			}
			results := make([]map[string]any, 0, end-st)
			for i := st; i < end; i++ {
				results = append(results, map[string]any{
					"key":    fmt.Sprintf("S%02d", i),
					"name":   fmt.Sprintf("Space %d", i),
					"type":   "global",
					"status": "current",
				})
			}
			links := map[string]string{}
			if end < total {
				links["next"] = fmt.Sprintf("/rest/api/space?start=%d&limit=%d", end, lim)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": results,
				"_links":  links,
			})
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		spaces, more, err := c.ListSpaces(context.Background(), ListSpacesOptions{All: true})
		if err != nil {
			t.Fatalf("ListSpaces(All): %v", err)
		}
		if len(spaces) != total || more {
			t.Fatalf("got len=%d more=%v, want len=%d more=false", len(spaces), more, total)
		}
		if spaces[0].Key != "S00" || spaces[total-1].Key != "S64" {
			t.Errorf("unexpected boundary items: first=%+v last=%+v", spaces[0], spaces[total-1])
		}
	})
}

func TestGetSpaceGlobalPersonalAndFallback(t *testing.T) {
	t.Run("global_space_with_context_path_and_crlf", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/confluence/rest/api/space/DEV" {
				t.Errorf("unexpected path %q", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if got := r.URL.Query().Get("expand"); got != "description.plain,homepage,metadata.labels,status" {
				t.Errorf("expand = %q, want description.plain,homepage,metadata.labels,status", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": 1001,
				"key": "DEV",
				"name": "Development",
				"type": "global",
				"status": "current",
				"description": {"plain": {"value": "Line 1\r\nLine 2\r\n"}},
				"homepage": {"id": "123456", "title": "Home"},
				"metadata": {"labels": {"results": [{"name": "engineering"}, {"name": "docs"}]}},
				"_links": {"webui": "/display/DEV"}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL + "/confluence", Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.GetSpace(context.Background(), "DEV")
		if err != nil {
			t.Fatalf("GetSpace(DEV): %v", err)
		}
		if sp.ID != 1001 || sp.Key != "DEV" || sp.Name != "Development" || sp.Type != "global" || sp.Status != "current" {
			t.Errorf("unexpected metadata: %+v", sp)
		}
		if sp.Description != "Line 1\nLine 2\n" {
			t.Errorf("Description = %q, want normalized LF", sp.Description)
		}
		if sp.Homepage == nil || sp.Homepage.ID != "123456" || sp.Homepage.Title != "Home" {
			t.Errorf("Homepage = %+v", sp.Homepage)
		}
		if len(sp.Labels) != 2 || sp.Labels[0] != "engineering" || sp.Labels[1] != "docs" {
			t.Errorf("Labels = %#v", sp.Labels)
		}
		if wantURL := srv.URL + "/confluence/display/DEV"; sp.URL != wantURL {
			t.Errorf("URL = %q, want %q", sp.URL, wantURL)
		}
	})

	t.Run("personal_space_tilde_path", func(t *testing.T) {
		var gotPath, gotExpand string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotExpand = r.URL.Query().Get("expand")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": 2002,
				"key": "~jdoe",
				"name": "Jane Doe",
				"type": "personal",
				"status": "current",
				"homepage": {"id": "654321", "title": "Jane Doe's Home"},
				"_links": {"webui": "/display/~jdoe"}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.GetSpace(context.Background(), "~jdoe")
		if err != nil {
			t.Fatalf("GetSpace(~jdoe): %v", err)
		}
		if gotPath != "/rest/api/space/~jdoe" {
			t.Errorf("path = %q, want /rest/api/space/~jdoe", gotPath)
		}
		if gotExpand != "description.plain,homepage,metadata.labels,status" {
			t.Errorf("expand = %q", gotExpand)
		}
		if sp.Key != "~jdoe" || sp.Type != "personal" || sp.URL != srv.URL+"/display/~jdoe" {
			t.Errorf("unexpected personal space: %+v", sp)
		}
	})

	t.Run("unexpanded_homepage_fallback_missing_webui_and_empty_labels", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"key": "~user@corp",
				"name": "User Space",
				"type": "personal",
				"status": "current",
				"homepage": {},
				"_expandable": {"homepage": "/rest/api/content/777?status=current"},
				"metadata": {"labels": {"results": []}},
				"_links": {}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.GetSpace(context.Background(), "~user@corp")
		if err != nil {
			t.Fatalf("GetSpace: %v", err)
		}
		if sp.Homepage == nil || sp.Homepage.ID != "777" || sp.Homepage.Title != "" {
			t.Errorf("Homepage = %+v, want ID=777 Title=''", sp.Homepage)
		}
		if wantURL := srv.URL + "/display/~user@corp"; sp.URL != wantURL {
			t.Errorf("URL = %q, want %q", sp.URL, wantURL)
		}
		if sp.Labels == nil || len(sp.Labels) != 0 {
			t.Errorf("Labels = %#v, want non-nil empty slice", sp.Labels)
		}
		b, err := json.Marshal(sp)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if !strings.Contains(string(b), `"labels":[]`) {
			t.Errorf("expected JSON labels:[], got %s", string(b))
		}
		if !strings.Contains(string(b), `"homepage":{"id":"777"}`) {
			t.Errorf("expected homepage without title, got %s", string(b))
		}
	})

	t.Run("empty_key_in_response_returns_invalid_response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/rest/api/space/DEV" {
				t.Errorf("unexpected path %q", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		_, err := c.GetSpace(context.Background(), "DEV")
		if err == nil {
			t.Fatalf("expected error on empty key response")
		}
		if got := output.ExitCodeOf(err); got != output.ExitError {
			t.Errorf("exit = %d, want %d", got, output.ExitError)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "invalid_response" {
			t.Errorf("error code = %v, want invalid_response", err)
		}
	})

	t.Run("http_error_status_mapping", func(t *testing.T) {
		cases := []struct {
			name     string
			status   int
			wantExit int
		}{
			{"404_not_found", http.StatusNotFound, output.ExitNotFound},
			{"401_unauthorized", http.StatusUnauthorized, output.ExitPermission},
			{"500_server_error", http.StatusInternalServerError, output.ExitNetwork},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"message":"boom"}`))
				}))
				defer srv.Close()

				hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
				c := New(hc)

				_, err := c.GetSpace(context.Background(), "MISSING")
				if err == nil {
					t.Fatalf("expected error for HTTP %d", tc.status)
				}
				if got := output.ExitCodeOf(err); got != tc.wantExit {
					t.Errorf("HTTP %d exit = %d, want %d (err=%v)", tc.status, got, tc.wantExit, err)
				}
			})
		}
	})
}

func TestCreateSpacePublicPrivateAndHomepageFallback(t *testing.T) {
	t.Run("public_with_direct_expanded_homepage_zero_followup", func(t *testing.T) {
		var getCalls atomic.Int32
		var gotMethod, gotPath string
		var gotPayload map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				getCalls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			gotMethod = r.Method
			gotPath = r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": 1001,
				"key": "DEV",
				"name": "Development",
				"type": "global",
				"status": "current",
				"homepage": {"id": "111", "title": "Development Home"},
				"_links": {"webui": "/display/DEV"}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.CreateSpace(context.Background(), "DEV", "Development", "", false)
		if err != nil {
			t.Fatalf("CreateSpace: %v", err)
		}
		if gotMethod != http.MethodPost || gotPath != "/rest/api/space" {
			t.Errorf("request = %s %s, want POST /rest/api/space", gotMethod, gotPath)
		}
		if getCalls.Load() != 0 {
			t.Errorf("follow-up GET calls = %d, want 0", getCalls.Load())
		}
		assertSpaceDescriptionPayload(t, gotPayload, "DEV", "Development", "")
		if sp.Homepage == nil || sp.Homepage.ID != "111" || sp.Homepage.Title != "Development Home" {
			t.Errorf("Homepage = %+v", sp.Homepage)
		}
	})

	t.Run("private_endpoint", func(t *testing.T) {
		var gotPath string
		var gotPayload map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"key": "SEC",
				"name": "Security",
				"type": "global",
				"status": "current",
				"homepage": {"id": "222", "title": "Sec Home"},
				"_links": {"webui": "/display/SEC"}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.CreateSpace(context.Background(), "SEC", "Security", "Private space", true)
		if err != nil {
			t.Fatalf("CreateSpace(private): %v", err)
		}
		if gotPath != "/rest/api/space/_private" {
			t.Errorf("path = %q, want /rest/api/space/_private", gotPath)
		}
		assertSpaceDescriptionPayload(t, gotPayload, "SEC", "Security", "Private space")
		if sp.Key != "SEC" || sp.Homepage == nil || sp.Homepage.ID != "222" {
			t.Errorf("unexpected created private space: %+v", sp)
		}
	})

	t.Run("unexpanded_homepage_performs_followup_get", func(t *testing.T) {
		var getCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/rest/api/space":
				_, _ = w.Write([]byte(`{
					"id": 1001,
					"key": "DEV",
					"name": "Development",
					"type": "global",
					"status": "current",
					"_expandable": {"homepage": "/rest/api/content/555"},
					"_links": {"webui": "/display/DEV"}
				}`))
			case r.Method == http.MethodGet && r.URL.Path == "/rest/api/space/DEV":
				getCalls.Add(1)
				_, _ = w.Write([]byte(`{
					"id": 1001,
					"key": "DEV",
					"name": "Development",
					"type": "global",
					"status": "current",
					"homepage": {"id": "555", "title": "Home"},
					"_links": {"webui": "/display/DEV"}
				}`))
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.CreateSpace(context.Background(), "DEV", "Development", "Desc", false)
		if err != nil {
			t.Fatalf("CreateSpace: %v", err)
		}
		if getCalls.Load() != 1 {
			t.Errorf("follow-up GET calls = %d, want 1", getCalls.Load())
		}
		if sp.Homepage == nil || sp.Homepage.ID != "555" || sp.Homepage.Title != "Home" {
			t.Errorf("Homepage = %+v, want {ID:555 Title:Home}", sp.Homepage)
		}
	})

	t.Run("followup_get_fails_with_503_still_succeeds_with_expandable_id", func(t *testing.T) {
		var getCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/rest/api/space":
				_, _ = w.Write([]byte(`{
					"id": 1001,
					"key": "DEV",
					"name": "Development",
					"type": "global",
					"status": "current",
					"_expandable": {"homepage": "/rest/api/content/555"},
					"_links": {"webui": "/display/DEV"}
				}`))
			case r.Method == http.MethodGet && r.URL.Path == "/rest/api/space/DEV":
				getCalls.Add(1)
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"message":"temporarily unavailable"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.CreateSpace(context.Background(), "DEV", "Development", "", false)
		if err != nil {
			t.Fatalf("CreateSpace should succeed despite 503 on follow-up GET, got err=%v", err)
		}
		if getCalls.Load() == 0 {
			t.Errorf("expected follow-up GET attempt")
		}
		if sp.Key != "DEV" || sp.Homepage == nil || sp.Homepage.ID != "555" || sp.Homepage.Title != "" {
			t.Errorf("got %+v (homepage=%+v), want Key=DEV Homepage={ID:555}", sp, sp.Homepage)
		}
	})

	t.Run("empty_key_in_response_returns_invalid_response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		_, err := c.CreateSpace(context.Background(), "DEV", "Development", "", false)
		if err == nil {
			t.Fatalf("expected error on empty key response")
		}
		if got := output.ExitCodeOf(err); got != output.ExitError {
			t.Errorf("exit = %d, want %d", got, output.ExitError)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "invalid_response" {
			t.Errorf("error code = %v, want invalid_response", err)
		}
	})
}

func TestUpdateSpacePayloadAndPersonalKey(t *testing.T) {
	t.Run("update_name_and_description_omits_homepage", func(t *testing.T) {
		var gotMethod, gotPath string
		var gotPayload map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": 1001,
				"key": "DEV",
				"name": "Dev Renamed",
				"type": "global",
				"status": "current",
				"description": {"plain": {"value": "Updated description"}},
				"_expandable": {"homepage": "/rest/api/content/123"},
				"_links": {"webui": "/display/DEV"}
			}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.UpdateSpace(context.Background(), "DEV", "Dev Renamed", "Updated description", "")
		if err != nil {
			t.Fatalf("UpdateSpace: %v", err)
		}
		if gotMethod != http.MethodPut || gotPath != "/rest/api/space/DEV" {
			t.Errorf("request = %s %s, want PUT /rest/api/space/DEV", gotMethod, gotPath)
		}
		assertSpaceDescriptionPayload(t, gotPayload, "DEV", "Dev Renamed", "Updated description")
		if _, exists := gotPayload["homepage"]; exists {
			t.Errorf("expected payload NOT to contain homepage key, got %v", gotPayload["homepage"])
		}
		if sp.Name != "Dev Renamed" || sp.Description != "Updated description" || sp.Homepage == nil || sp.Homepage.ID != "123" {
			t.Errorf("unexpected updated space: %+v", sp)
		}
	})

	t.Run("clearing_description_sends_empty_plain_not_null", func(t *testing.T) {
		var gotPayload map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"key":"DEV","name":"Dev","type":"global","status":"current"}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		if _, err := c.UpdateSpace(context.Background(), "DEV", "Dev", "", ""); err != nil {
			t.Fatalf("UpdateSpace(clear desc): %v", err)
		}
		if gotPayload["description"] == nil {
			t.Fatalf("description must not be null")
		}
		assertSpaceDescriptionPayload(t, gotPayload, "DEV", "Dev", "")
	})

	t.Run("changing_homepage_includes_homepage_id", func(t *testing.T) {
		var gotPayload map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"key":"DEV","name":"Dev","type":"global","status":"current","homepage":{"id":"888","title":"Overview"}}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.UpdateSpace(context.Background(), "DEV", "Dev", "Keep desc", "888")
		if err != nil {
			t.Fatalf("UpdateSpace(homepage): %v", err)
		}
		hp, ok := gotPayload["homepage"].(map[string]any)
		if !ok || hp["id"] != "888" {
			t.Errorf("payload homepage = %#v, want {id:888}", gotPayload["homepage"])
		}
		if sp.Homepage == nil || sp.Homepage.ID != "888" || sp.Homepage.Title != "Overview" {
			t.Errorf("returned homepage = %+v", sp.Homepage)
		}
	})

	t.Run("personal_space_update_path", func(t *testing.T) {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"key":"~jdoe","name":"Jane Doe","type":"personal","status":"current"}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		sp, err := c.UpdateSpace(context.Background(), "~jdoe", "Jane Doe", "Bio", "")
		if err != nil {
			t.Fatalf("UpdateSpace(~jdoe): %v", err)
		}
		if gotPath != "/rest/api/space/~jdoe" {
			t.Errorf("path = %q, want /rest/api/space/~jdoe", gotPath)
		}
		if sp.Key != "~jdoe" {
			t.Errorf("Key = %q, want ~jdoe", sp.Key)
		}
	})

	t.Run("empty_key_in_response_returns_invalid_response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()

		hc, _ := httpx.New(httpx.Options{BaseURL: srv.URL, Token: config.NewSecret("tok")})
		c := New(hc)

		_, err := c.UpdateSpace(context.Background(), "DEV", "Dev", "", "")
		if err == nil {
			t.Fatalf("expected error on empty key response")
		}
		if got := output.ExitCodeOf(err); got != output.ExitError {
			t.Errorf("exit = %d, want %d", got, output.ExitError)
		}
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "invalid_response" {
			t.Errorf("error code = %v, want invalid_response", err)
		}
	})
}

func assertSpaceDescriptionPayload(t *testing.T, payload map[string]any, wantKey, wantName, wantDesc string) {
	t.Helper()
	if payload["key"] != wantKey {
		t.Errorf("payload.key = %#v, want %q", payload["key"], wantKey)
	}
	if payload["name"] != wantName {
		t.Errorf("payload.name = %#v, want %q", payload["name"], wantName)
	}
	descObj, ok := payload["description"].(map[string]any)
	if !ok || descObj == nil {
		t.Fatalf("payload.description = %#v, want object", payload["description"])
	}
	plainObj, ok := descObj["plain"].(map[string]any)
	if !ok || plainObj == nil {
		t.Fatalf("payload.description.plain = %#v, want object", descObj["plain"])
	}
	if plainObj["value"] != wantDesc {
		t.Errorf("payload.description.plain.value = %#v, want %q", plainObj["value"], wantDesc)
	}
	if plainObj["representation"] != "plain" {
		t.Errorf("payload.description.plain.representation = %#v, want plain", plainObj["representation"])
	}
}
