package confluence

// ServerInfo holds Confluence DC /rest/applinks/1.0/manifest metadata.
type ServerInfo struct {
	Name    string `json:"name,omitempty"`
	TypeID  string `json:"type_id,omitempty"`
	Version string `json:"version"`
	URL     string `json:"url,omitempty"`
}

// User represents a Confluence DC user (§9.4).
type User struct {
	Username    string `json:"username"`
	UserKey     string `json:"user_key"`
	DisplayName string `json:"display_name"`
	Active      bool   `json:"active"`
}

// Space represents a Confluence space.
type Space struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
}

// SpaceHomepage represents a Confluence space's designated homepage reference.
type SpaceHomepage struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// SpaceSummary represents one Confluence space entry from GET /rest/api/space.
type SpaceSummary struct {
	ID       int64          `json:"id,omitempty"`
	Key      string         `json:"key"`
	Name     string         `json:"name"`
	Type     string         `json:"type"`
	Status   string         `json:"status"`
	Homepage *SpaceHomepage `json:"homepage"`
	URL      string         `json:"url"`
}

// SpaceDetails represents a Confluence space card from GET/POST/PUT /rest/api/space/{key}.
type SpaceDetails struct {
	ID          int64          `json:"id,omitempty"`
	Key         string         `json:"key"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Status      string         `json:"status"`
	Description string         `json:"description"`
	Homepage    *SpaceHomepage `json:"homepage"`
	Labels      []string       `json:"labels"`
	URL         string         `json:"url"`
}

// Version represents a Confluence content version.
type Version struct {
	Number  int    `json:"number"`
	When    string `json:"when"`
	By      *User  `json:"by"`
	Message string `json:"message,omitempty"`
	Minor   bool   `json:"minor"`
}

// Created holds page creation metadata.
type Created struct {
	When string `json:"when"`
	By   *User  `json:"by"`
}

// Ancestor represents one parent page in the ancestor chain.
type Ancestor struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Page represents a Confluence page (§9.4).
type Page struct {
	ID                      string     `json:"id"`
	Type                    string     `json:"-"`
	Title                   string     `json:"title"`
	Status                  string     `json:"status"`
	URL                     string     `json:"url"`
	Space                   Space      `json:"space"`
	Version                 Version    `json:"version"`
	Created                 Created    `json:"created"`
	Ancestors               []Ancestor `json:"ancestors"`
	Parent                  *Ancestor  `json:"parent"`
	Labels                  []string   `json:"labels"`
	ChildrenCount           int        `json:"children_count"`
	ChildrenCountPartial    bool       `json:"children_count_partial"`
	AttachmentsCount        int        `json:"attachments_count"`
	AttachmentsCountPartial bool       `json:"attachments_count_partial"`
	StorageBody             string     `json:"-"`
}

// SearchItem represents one Confluence CQL search hit (§9.4).
type SearchItem struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	Space        string `json:"space"`
	URL          string `json:"url"`
	LastModified string `json:"last_modified"`
	Excerpt      string `json:"excerpt,omitempty"`
}

// SearchResult holds Confluence CQL search results (§9.4).
type SearchResult struct {
	Total   int          `json:"total"`
	Start   int          `json:"start"`
	Limit   int          `json:"limit"`
	Results []SearchItem `json:"results"`
}

// ChildItem represents one child page entry (§9.4).
type ChildItem struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
}

// Comment represents a Confluence page comment (body kept as storage XHTML in domain layer;
// CLI converts to Markdown using internal/convert).
type Comment struct {
	ID             string `json:"id"`
	Author         *User  `json:"author"`
	Created        string `json:"created"`
	Location       string `json:"location"`
	ParentID       string `json:"parent_id"`
	StorageBody    string `json:"-"`
	Body           string `json:"body"`
	RepliesCount   int    `json:"-"`
	RepliesPartial bool   `json:"-"`
}

// Attachment represents a Confluence page attachment (§9.4).
type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	Size        int64  `json:"size"`
	MIMEType    string `json:"mime_type"`
	Created     string `json:"created"`
	Author      *User  `json:"author"`
	Creator     *User  `json:"-"`
	Version     int    `json:"version"`
	PageID      string `json:"page_id"`
	DownloadURL string `json:"-"`
}

// VersionEntry represents one entry from /rest/experimental/content/{id}/version (§11.5).
type VersionEntry struct {
	Number    int    `json:"number"`
	When      string `json:"when"`
	By        *User  `json:"by"`
	Message   string `json:"message,omitempty"`
	MinorEdit bool   `json:"minor"`
}

// UploadFile describes one local file to upload to a Confluence page.
type UploadFile struct {
	Path        string
	Name        string
	ContentType string
}
