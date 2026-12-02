package config

import "testing"

func TestNormalizeURLAndContextPaths(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"HTTPS://Jira.Example.COM:443/jira/", "https://jira.example.com/jira", false},
		{"http://jira.example.com:80/", "http://jira.example.com", false},
		{"https://wiki.example.com:8443/app/", "https://wiki.example.com:8443/app", false},
		{"https://wiki.example.com", "https://wiki.example.com", false},
		{"ftp://jira.example.com", "", true},
		{"jira.example.com", "", true},
		{"https://", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeURL(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeURL(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeURL(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestURLHasPrefixContextPathBoundary(t *testing.T) {
	base := "https://corp.example.com/confluence"
	if rest, ok := URLHasPrefix("http://corp.example.com/confluence/pages/viewpage.action?pageId=123", base); !ok || rest != "/pages/viewpage.action" {
		t.Fatalf("expected match with rest '/pages/viewpage.action', got ok=%v rest=%q", ok, rest)
	}
	if rest, ok := URLHasPrefix("https://corp.example.com/confluence", base); !ok || rest != "" {
		t.Fatalf("expected exact base match, got ok=%v rest=%q", ok, rest)
	}
	if _, ok := URLHasPrefix("https://corp.example.com/confluence2/pages/123", base); ok {
		t.Fatalf("must NOT match sibling context path /confluence2")
	}
	if _, ok := URLHasPrefix("https://corp.example.com:8443/confluence/pages/123", base); ok {
		t.Fatalf("must NOT match different non-default port")
	}
	if rest, ok := URLHasPrefix("https://jira.example.com/browse/PROJ-1", "https://jira.example.com"); !ok || rest != "/browse/PROJ-1" {
		t.Fatalf("root base match failed: ok=%v rest=%q", ok, rest)
	}
}

func TestDisplayHostAndOrigin(t *testing.T) {
	if got := DisplayHost("https://jira.example.com"); got != "jira.example.com" {
		t.Fatalf("DisplayHost = %q", got)
	}
	if got := DisplayHost("https://corp.example.com:8443/confluence"); got != "corp.example.com:8443/confluence" {
		t.Fatalf("DisplayHost with port+path = %q", got)
	}
	orig, err := Origin("https://corp.example.com:443/confluence/pages/1")
	if err != nil || orig != "https://corp.example.com" {
		t.Fatalf("Origin = %q, err=%v", orig, err)
	}
	if !SameOrigin("https://jira.example.com:443/a", "https://JIRA.example.com/b") {
		t.Fatalf("expected SameOrigin")
	}
	if SameOrigin("https://jira.example.com/a", "http://jira.example.com/a") {
		t.Fatalf("scheme change must not be SameOrigin")
	}
	if !SameHostIgnoreScheme("http://jira.example.com/app", "https://jira.example.com:443/app/") {
		t.Fatalf("expected SameHostIgnoreScheme")
	}
}
