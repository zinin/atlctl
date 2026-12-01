package jira

// ServerInfo holds Jira DC /rest/api/2/serverInfo metadata.
type ServerInfo struct {
	BaseURL        string `json:"base_url"`
	Version        string `json:"version"`
	DeploymentType string `json:"deployment_type,omitempty"`
	ServerTitle    string `json:"server_title,omitempty"`
}

// User represents a Jira DC user (§9.4).
type User struct {
	Username    string `json:"username"`
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Active      bool   `json:"active"`
}

// Field represents a Jira field from /rest/api/2/field.
type Field struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Custom bool        `json:"custom"`
	Schema FieldSchema `json:"schema,omitempty"`
}

// FieldSchema describes a Jira field's schema type.
type FieldSchema struct {
	Type     string `json:"type,omitempty"`
	Items    string `json:"items,omitempty"`
	System   string `json:"system,omitempty"`
	Custom   string `json:"custom,omitempty"`
	CustomID int    `json:"custom_id,omitempty"`
}

// IssueRef is a compact reference to a related Jira issue.
type IssueRef struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}

// IssueLink describes a link between two Jira issues (§9.4).
type IssueLink struct {
	ID        string   `json:"id"`
	Type      string   `json:"type"`
	Direction string   `json:"direction"`
	Phrase    string   `json:"phrase"`
	Issue     IssueRef `json:"issue"`
}

// RemoteLink describes an external web/wiki link on a Jira issue (§9.4).
type RemoteLink struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	URL          string `json:"url"`
	Relationship string `json:"relationship"`
	Application  string `json:"application"`
}

// Attachment describes a Jira issue attachment (§9.4).
type Attachment struct {
	ID         string `json:"id"`
	Filename   string `json:"filename"`
	Size       int64  `json:"size"`
	MIMEType   string `json:"mime_type"`
	Created    string `json:"created"`
	Author     *User  `json:"author"`
	ContentURL string `json:"-"`
}

// CommentVisibility represents a Jira comment restriction.
type CommentVisibility struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Comment represents a Jira issue comment (§9.4).
type Comment struct {
	ID           string             `json:"id"`
	Author       *User              `json:"author"`
	Created      string             `json:"created"`
	Updated      string             `json:"updated"`
	Body         string             `json:"body"`
	Visibility   *CommentVisibility `json:"visibility"`
	RenderedBody string             `json:"rendered_body,omitempty"`
}

// CommentsPage holds a window of comments for an issue (§9.4).
type CommentsPage struct {
	Total int       `json:"total"`
	Shown int       `json:"shown"`
	Items []Comment `json:"items"`
}

// Issue is the full structured representation of a Jira issue (§9.4).
type Issue struct {
	Key              string            `json:"key"`
	ID               string            `json:"id"`
	URL              string            `json:"url"`
	Summary          string            `json:"summary"`
	Type             string            `json:"type"`
	Status           string            `json:"status"`
	StatusCategory   string            `json:"status_category"`
	Priority         string            `json:"priority"`
	Resolution       *string           `json:"resolution"`
	Assignee         *User             `json:"assignee"`
	Reporter         *User             `json:"reporter"`
	Creator          *User             `json:"creator"`
	Created          string            `json:"created"`
	Updated          string            `json:"updated"`
	Due              *string           `json:"due"`
	Labels           []string          `json:"labels"`
	Components       []string          `json:"components"`
	FixVersions      []string          `json:"fix_versions"`
	AffectsVersions  []string          `json:"affects_versions"`
	Parent           *IssueRef         `json:"parent"`
	Subtasks         []IssueRef        `json:"subtasks"`
	Links            []IssueLink       `json:"links"`
	RemoteLinks      []RemoteLink      `json:"remote_links"`
	RemoteLinksError string            `json:"remote_links_error,omitempty"`
	Attachments      []Attachment      `json:"attachments"`
	Description      string            `json:"description"`
	Environment      string            `json:"environment,omitempty"`
	CustomFields     map[string]string `json:"custom_fields"`
	Comments         CommentsPage      `json:"comments"`
}

// SearchItem represents one row in a Jira JQL search result (§9.4).
type SearchItem struct {
	Key         string            `json:"key"`
	Type        string            `json:"type"`
	Status      string            `json:"status"`
	Priority    string            `json:"priority"`
	Assignee    *User             `json:"assignee"`
	Updated     string            `json:"updated"`
	Summary     string            `json:"summary"`
	ExtraFields map[string]string `json:"extra_fields,omitempty"`
}

// SearchResult holds paginated JQL search results (§9.4).
type SearchResult struct {
	Total  int          `json:"total"`
	Start  int          `json:"start"`
	Limit  int          `json:"limit"`
	Issues []SearchItem `json:"issues"`
}
