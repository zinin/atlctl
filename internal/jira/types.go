package jira

import "time"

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
	Key          string            `json:"key"`
	Type         string            `json:"type"`
	Status       string            `json:"status"`
	Priority     string            `json:"priority"`
	Assignee     *User             `json:"assignee"`
	Updated      string            `json:"updated"`
	Summary      string            `json:"summary"`
	ExtraFields  map[string]string `json:"extra_fields,omitempty"`
	CustomFields map[string]string `json:"custom_fields,omitempty"`
}

// SearchResult holds paginated JQL search results (§9.4).
type SearchResult struct {
	Total  int          `json:"total"`
	Start  int          `json:"start"`
	Limit  int          `json:"limit"`
	Issues []SearchItem `json:"issues"`
}

// AllowedValue represents one permitted value for a Jira field.
type AllowedValue struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

// Display returns the human-readable label for an AllowedValue (value, name, or id).
func (a AllowedValue) Display() string {
	if a.Value != "" {
		return a.Value
	}
	if a.Name != "" {
		return a.Name
	}
	return a.ID
}

// FormatSchemaType formats a Jira FieldSchema into a concise type string (e.g. "array<option>").
func FormatSchemaType(s FieldSchema) string {
	if s.Type == "array" && s.Items != "" {
		return "array<" + s.Items + ">"
	}
	if s.Type != "" {
		return s.Type
	}
	if s.System != "" {
		return s.System
	}
	return "any"
}

// TransitionField describes a field shown on a Jira workflow transition screen (§9.4).
type TransitionField struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Required        bool           `json:"required"`
	HasDefaultValue bool           `json:"has_default_value"`
	Type            string         `json:"type"`
	Schema          FieldSchema    `json:"schema,omitempty"`
	AllowedValues   []AllowedValue `json:"allowed_values"`
}

// Transition represents an available Jira workflow transition (§9.4).
type Transition struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	ToStatus string            `json:"to_status"`
	Fields   []TransitionField `json:"fields"`
}

// IssueTypeMeta describes an issue type returned by createmeta (§11.3).
type IssueTypeMeta struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Subtask     bool   `json:"subtask"`
}

// FieldMeta describes a Jira field's create/edit metadata and allowed values (§11.3).
type FieldMeta struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Required        bool           `json:"required"`
	Schema          FieldSchema    `json:"schema,omitempty"`
	Operations      []string       `json:"operations"`
	AllowedValues   []AllowedValue `json:"allowed_values"`
	HasDefaultValue bool           `json:"has_default_value,omitempty"`
}

// LinkType describes a Jira issue link type (§11.3).
type LinkType struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Inward  string `json:"inward"`
	Outward string `json:"outward"`
}

// Component describes a Jira project component (§11.3).
type Component struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Lead        *User  `json:"lead"`
}

// Permissions maps Jira permission keys (e.g. "DELETE_ISSUES") to whether the user holds them.
type Permissions map[string]bool

// IssueHistory holds the normalized changelog of a Jira issue.
type IssueHistory struct {
	Key         string             `json:"key"`
	Summary     string             `json:"summary"`
	Total       int                `json:"total"`
	Shown       int                `json:"shown"`
	Truncated   bool               `json:"truncated,omitempty"`
	Histories   []HistoryRecord    `json:"histories"`
	Diagnostics HistoryDiagnostics `json:"-"`
}

// HistoryRecord represents one changelog entry on a Jira issue.
type HistoryRecord struct {
	ID        string        `json:"id"`
	Created   string        `json:"created"`
	Author    *User         `json:"author"`
	Items     []HistoryItem `json:"items"`
	createdAt time.Time     // parsed created; zero when createdOK is false
	createdOK bool
}

// HistoryItem represents one field change inside a HistoryRecord.
type HistoryItem struct {
	Field         string `json:"field"`
	FieldID       string `json:"field_id"`
	FieldType     string `json:"field_type"`
	From          string `json:"from"`
	FromString    string `json:"from_string"`
	To            string `json:"to"`
	ToString      string `json:"to_string"`
	serverFieldID bool   // FieldID came from Jira's fieldId
}

// HistoryDiagnostics carries structured warnings and hints from history filtering.
// Slices are nil when there is nothing to report (tests compare with reflect.DeepEqual).
type HistoryDiagnostics struct {
	Fetched            int                // records Jira returned
	ReportedTotal      int                // changelog.total (0 when absent)
	UnmatchedFields    []string           // typo candidates, in spec order
	UnmatchedAuthors   []string           // author values with no author in the full history
	AmbiguousFields    []AmbiguousSpec    // spec matched both system and custom fields
	OrphanNameMatches  []OrphanNameMatch  // name specs that also selected entries of a renamed or deleted custom field
	PseudoFieldClashes []PseudoFieldClash // specs naming a history pseudo-field that a current custom field also uses
	SharedNames        []SharedName       // shown items whose name several current custom fields share
	UnknownCustomNames []string           // rename-hint candidates, sorted, deduplicated, uncapped
	UnparsedDates      int                // records dropped by time bounds because created did not parse
}

// AmbiguousSpec records a field specifier that matched both system and custom Jira fields.
type AmbiguousSpec struct {
	Spec     string
	FieldIDs []string // sorted
}

// OrphanNameMatch records a field specifier that resolved to current fields and also selected
// history entries of a custom field that is no longer a Jira field under that name (renamed or deleted).
type OrphanNameMatch struct {
	Spec     string
	FieldIDs []string // sorted IDs of the current fields the spec resolved to
}

// PseudoFieldClash records a field specifier that names a non-custom Jira history pseudo-field
// (Workflow, RemoteIssueLink, ProjectImport) and also matches current custom fields with that name.
type PseudoFieldClash struct {
	Spec     string
	FieldIDs []string // sorted IDs of the current custom fields with that name
}

// SharedName records a custom field name shared by multiple current Jira custom fields.
type SharedName struct {
	Name     string
	FieldIDs []string // sorted
}

// TimeTracking holds Jira issue time-tracking fields.
type TimeTracking struct {
	OriginalEstimate         string `json:"original_estimate"`
	RemainingEstimate        string `json:"remaining_estimate"`
	TimeSpent                string `json:"time_spent"`
	OriginalEstimateSeconds  *int64 `json:"original_estimate_seconds"`
	RemainingEstimateSeconds *int64 `json:"remaining_estimate_seconds"`
	TimeSpentSeconds         *int64 `json:"time_spent_seconds"`
}

// TimeTrackingConfig holds Jira DC time-tracking configuration from /rest/api/2/configuration.
type TimeTrackingConfig struct {
	Enabled            bool
	WorkingHoursPerDay float64
	WorkingDaysPerWeek float64
}

// Worklog represents a Jira issue worklog entry.
type Worklog struct {
	ID               string      `json:"id"`
	IssueID          string      `json:"issue_id"`
	Author           *User       `json:"author"`
	UpdateAuthor     *User       `json:"update_author"`
	Started          string      `json:"started"`
	Created          string      `json:"created"`
	Updated          string      `json:"updated"`
	TimeSpent        string      `json:"time_spent"`
	TimeSpentSeconds int64       `json:"time_spent_seconds"`
	Comment          string      `json:"comment"`
	Visibility       *Visibility `json:"visibility"`
	startedAt        time.Time
	startedOK        bool
}

// StartedTime returns the parsed started timestamp and whether it parsed cleanly.
func (w Worklog) StartedTime() (time.Time, bool) {
	return w.startedAt, w.startedOK
}

// WorklogsResult holds the normalized worklogs and summary for a Jira issue.
type WorklogsResult struct {
	Key            string             `json:"key"`
	Summary        string             `json:"summary"`
	Total          int                `json:"total"`
	Shown          int                `json:"shown"`
	Truncated      bool               `json:"truncated,omitempty"`
	ShownSeconds   int64              `json:"shown_seconds"`
	ShownFormatted string             `json:"shown_formatted"`
	TimeTracking   TimeTracking       `json:"time_tracking"`
	Worklogs       []Worklog          `json:"worklogs"`
	Diagnostics    WorklogDiagnostics `json:"-"`
}

// WorklogDiagnostics carries structured warnings from worklog listing and filtering.
type WorklogDiagnostics struct {
	Fetched          int
	ReportedTotal    int
	UnmatchedAuthors []string
	UnparsedDates    int
}
