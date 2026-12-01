package profile

import (
	"testing"

	"github.com/zinin/atlctl/internal/output"
)

func TestParseJiraTargets(t *testing.T) {
	cases := []struct {
		raw        string
		wantKey    string
		wantProj   string
		wantHasURL bool
		wantErr    bool
	}{
		{"proj-123", "PROJ-123", "PROJ", false, false},
		{"AB_1-99", "AB_1-99", "AB_1", false, false},
		{"https://jira.example.com/browse/proj-1?focusedCommentId=5#comment-5", "PROJ-1", "PROJ", true, false},
		{"https://jira.example.com/jira/projects/P/issues/PROJ-2", "PROJ-2", "PROJ", true, false},
		{"https://jira.example.com/rest/api/2/issue/proj-3", "PROJ-3", "PROJ", true, false},
		{"https://jira.example.com/secure/Dashboard.jspa", "", "", false, true},
		{"123-456", "", "", false, true},
		{"", "", "", false, true},
	}
	for _, tc := range cases {
		got, err := ParseJiraTarget(tc.raw)
		if tc.wantErr {
			if output.ExitCodeOf(err) != output.ExitUsage {
				t.Errorf("ParseJiraTarget(%q) exit = %d (err=%v), want ExitUsage (2)", tc.raw, output.ExitCodeOf(err), err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseJiraTarget(%q) error: %v", tc.raw, err)
			continue
		}
		if got.Key != tc.wantKey || got.ProjectKey != tc.wantProj || (got.RawURL != "") != tc.wantHasURL {
			t.Errorf("ParseJiraTarget(%q) = %+v", tc.raw, got)
		}
	}
}

func TestParseConfluenceTargets(t *testing.T) {
	cases := []struct {
		raw      string
		wantID   string
		wantSpc  string
		wantTit  string
		wantTiny string
		wantAtt  string
		wantErr  bool
	}{
		{"123456", "123456", "", "", "", "", false},
		{"~user:My:Title", "", "~user", "My:Title", "", "", false},
		{"SPACE:Page Title", "", "SPACE", "Page Title", "", "", false},
		{"https://wiki.example.com/pages/viewpage.action?pageId=99", "99", "", "", "", "", false},
		{"https://wiki.example.com/pages/viewpage.action?spaceKey=DEV&title=Run+Book", "", "DEV", "Run Book", "", "", false},
		{"https://wiki.example.com/display/SPACE/Title+With+Pluses", "", "SPACE", "Title With Pluses", "", "", false},
		{"https://corp.example.com/confluence/display/DEV/API+Guide", "", "DEV", "API Guide", "", "", false},
		{"https://wiki.example.com/spaces/SPACE/pages/99/some-slug", "99", "", "", "", "", false},
		{"https://wiki.example.com/x/AbCd12", "", "", "", "AbCd12", "", false},
		{"https://wiki.example.com/download/attachments/99/screen%201.png?version=1", "99", "", "", "", "screen 1.png", false},
		{"https://wiki.example.com/download/attachments/99/report%2520v2.pdf", "99", "", "", "", "report%20v2.pdf", false},
		{"https://wiki.example.com/download/attachments/99/foo%2Fbar.png", "99", "", "", "", "foo/bar.png", false},
		{"https:/wiki.example.com/pages/123", "", "", "", "", "", true},
		{"https://wiki.example.com/unknown/path", "", "", "", "", "", true},
		{"", "", "", "", "", "", true},
	}
	for _, tc := range cases {
		got, err := ParseConfluenceTarget(tc.raw)
		if tc.wantErr {
			if output.ExitCodeOf(err) != output.ExitUsage {
				t.Errorf("ParseConfluenceTarget(%q) exit = %d (err=%v), want ExitUsage (2)", tc.raw, output.ExitCodeOf(err), err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseConfluenceTarget(%q) error: %v", tc.raw, err)
			continue
		}
		if got.PageID != tc.wantID || got.SpaceKey != tc.wantSpc || got.Title != tc.wantTit || got.ShortCode != tc.wantTiny || got.AttachmentName != tc.wantAtt {
			t.Errorf("ParseConfluenceTarget(%q) = %+v", tc.raw, got)
		}
	}
}
