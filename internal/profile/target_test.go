package profile

import (
	"errors"
	"strings"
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

func TestParseConfluenceSpaceTargets(t *testing.T) {
	cases := []struct {
		raw        string
		wantKey    string
		wantHasURL bool
		wantErr    bool
	}{
		// Bare keys accepted.
		{"DEV", "DEV", false, false},
		{"ds", "ds", false, false},
		{"~jdoe", "~jdoe", false, false},
		{"~j.doe", "~j.doe", false, false},
		{"~user@corp.local", "~user@corp.local", false, false},
		{"  DEV  ", "DEV", false, false},

		// Space URLs accepted.
		{"https://wiki.example.com/display/DEV", "DEV", true, false},
		{"https://wiki.example.com/display/~jdoe/", "~jdoe", true, false},
		{"https://corp.example.com/confluence/display/%7Euser%40corp.local/?src=sidebar#top", "~user@corp.local", true, false},
		{"https://wiki.example.com/spaces/DEV", "DEV", true, false},
		{"https://wiki.example.com/spaces/DEV/overview?src=nav", "DEV", true, false},
		{"https://corp.example.com/confluence/spaces/~jdoe/overview/", "~jdoe", true, false},
		{"https://wiki.example.com/spaces/~user.action", "~user.action", true, false},
		{"https://wiki.example.com/spaces/%7Euser.action/overview", "~user.action", true, false},
		{"https://wiki.example.com/spaces/viewspace.action?key=DEV", "DEV", true, false},
		{"https://corp.example.com/confluence/spaces/viewspace.action?key=~jdoe", "~jdoe", true, false},
		{"https://wiki.example.com/rest/api/space/DEV", "DEV", true, false},
		{"https://wiki.example.com/rest/api/space/~jdoe/", "~jdoe", true, false},

		// Rejected bare keys and invalid targets.
		{"", "", false, true},
		{"   ", "", false, true},
		{"~", "", false, true},
		{".", "", false, true},
		{"..", "", false, true},
		{"DEV:Home", "", false, true},
		{"DEV/sub", "", false, true},
		{"DEV?x=1", "", false, true},
		{"DEV#frag", "", false, true},
		{strings.Repeat("A", 256), "", false, true},
		{"\xff", "", false, true},

		// Rejected page URLs and non-space / unsafe URLs.
		{"https://wiki.example.com/display/DEV/Home", "", false, true},
		{"https://wiki.example.com/display/spaces/Home", "", false, true},
		{"https://wiki.example.com/spaces/DEV/pages/12345", "", false, true},
		{"https://wiki.example.com/pages/viewpage.action?pageId=12345", "", false, true},
		{"https://wiki.example.com/spaces/viewspace.action", "", false, true},
		{"https://wiki.example.com/spaces/viewspace.action/?key=DEV", "", false, true},
		{"https://wiki.example.com/spaces/viewspace.action?key=..", "", false, true},
		{"https://wiki.example.com/spaces/viewspacesummary.action?key=DEV", "", false, true},
		{"https://wiki.example.com/spaces/editspace.action?key=DEV", "", false, true},
		{"https://wiki.example.com/spaces/createspace-start.action", "", false, true},
		{"https://wiki.example.com/spaces/EditSpace.ACTION?key=DEV", "", false, true},
		{"https://wiki.example.com/spaces/editspace%2Eaction", "", false, true},
		{"https://wiki.example.com/spaces/editspace.action/overview", "", false, true},
		{"https://wiki.example.com/rest/api/space/DEV/content", "", false, true},
		{"https://wiki.example.com/display/%2E%2E", "", false, true},
		{"https://wiki.example.com/display/a%2Fb", "", false, true},
		{"https://wiki.example.com/display/DEV%20SPACE", "", false, true},
		{"https://wiki.example.com/display/%FF", "", false, true},
		{"https://wiki.example.com/spaces/viewspace.action?key=%FF", "", false, true},
		{"https://wiki.example.com/rest/api/space/%FF", "", false, true},
		{"https:/wiki.example.com/display/DEV", "", false, true},
		{"ftp://wiki.example.com/display/DEV", "", false, true},
		{"https://wiki.example.com/unknown/DEV", "", false, true},
	}
	for _, tc := range cases {
		got, err := ParseConfluenceSpaceTarget(tc.raw)
		if tc.wantErr {
			if output.ExitCodeOf(err) != output.ExitUsage {
				t.Errorf("ParseConfluenceSpaceTarget(%q) exit = %d (err=%v), want ExitUsage (2)", tc.raw, output.ExitCodeOf(err), err)
				continue
			}
			var ce *output.CLIError
			if !errors.As(err, &ce) || ce.Code != "invalid_confluence_space_target" {
				t.Errorf("ParseConfluenceSpaceTarget(%q) code = %v, want invalid_confluence_space_target", tc.raw, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseConfluenceSpaceTarget(%q) error: %v", tc.raw, err)
			continue
		}
		if got.SpaceKey != tc.wantKey || (got.RawURL != "") != tc.wantHasURL {
			t.Errorf("ParseConfluenceSpaceTarget(%q) = %+v, want SpaceKey=%q hasURL=%v", tc.raw, got, tc.wantKey, tc.wantHasURL)
		}
		if tc.wantHasURL && got.RawURL != strings.TrimSpace(tc.raw) {
			t.Errorf("ParseConfluenceSpaceTarget(%q) RawURL = %q, want %q", tc.raw, got.RawURL, strings.TrimSpace(tc.raw))
		}
	}
}
