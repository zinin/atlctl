package jira

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/zinin/atlctl/internal/output"
)

// HistoryOptions configures issue changelog filtering in GetIssueHistory.
type HistoryOptions struct {
	Fields  []string // raw field filter values; split inside the domain when not matching whole names
	Authors []string // raw author filter values; never split
	Since   *TimeBound
	Until   *TimeBound
}

type rawIssueHistory struct {
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
	} `json:"fields"`
	Changelog *rawChangelog `json:"changelog"`
}

type rawChangelog struct {
	Total     *int               `json:"total"`
	Histories []rawHistoryRecord `json:"histories"`
}

type rawHistoryRecord struct {
	ID      any              `json:"id"`
	Author  *rawUser         `json:"author"`
	Created string           `json:"created"`
	Items   []rawHistoryItem `json:"items"`
}

type rawHistoryItem struct {
	Field      string `json:"field"`
	FieldType  string `json:"fieldtype"`
	FieldID    string `json:"fieldId"`
	From       any    `json:"from"`
	FromString any    `json:"fromString"`
	To         any    `json:"to"`
	ToString   any    `json:"toString"`
}

// GetIssueHistory fetches, normalizes, sorts, and filters the changelog for a Jira issue.
func (c *Client) GetIssueHistory(ctx context.Context, key string, opts HistoryOptions) (*IssueHistory, error) {
	// 1. Fetch the issue with expanded changelog before touching /field.
	q := url.Values{}
	q.Set("expand", "changelog")
	q.Set("fields", "summary")
	path := fmt.Sprintf("/rest/api/2/issue/%s?%s", url.PathEscape(key), q.Encode())

	var raw rawIssueHistory
	if _, err := c.http.GetJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	if raw.Changelog == nil || raw.Changelog.Histories == nil {
		return nil, output.NewError(output.ExitError, "changelog_missing",
			fmt.Sprintf("Jira returned no changelog for %s", key), "")
	}

	// 2. Load field definitions and index them.
	fields, err := c.GetFields(ctx)
	if err != nil {
		return nil, err
	}
	idx := newFieldIndex(fields)

	// 3. Build normalized records and derive field IDs.
	records := make([]HistoryRecord, 0, len(raw.Changelog.Histories))
	allCreatedParsed := true
	for _, rh := range raw.Changelog.Histories {
		createdAt, createdOK := parseJiraTime(rh.Created)
		if !createdOK {
			allCreatedParsed = false
		}
		items := make([]HistoryItem, 0, len(rh.Items))
		for _, ri := range rh.Items {
			serverID := strings.TrimSpace(ri.FieldID)
			items = append(items, HistoryItem{
				Field:         ri.Field,
				FieldID:       idx.deriveFieldID(ri.FieldType, ri.Field, serverID),
				FieldType:     ri.FieldType,
				From:          historyValue(ri.From),
				FromString:    historyValue(ri.FromString),
				To:            historyValue(ri.To),
				ToString:      historyValue(ri.ToString),
				serverFieldID: serverID != "",
			})
		}
		records = append(records, HistoryRecord{
			ID:        stringifyAny(rh.ID),
			Created:   normalizeRFC3339(rh.Created),
			Author:    rh.Author.toUser(),
			Items:     items,
			createdAt: createdAt,
			createdOK: createdOK,
		})
	}

	// 4. Stable sort by createdAt only when every record parsed.
	if allCreatedParsed {
		slices.SortStableFunc(records, func(a, b HistoryRecord) int {
			return a.createdAt.Compare(b.createdAt)
		})
	}

	// 5. Compute counters and truncation metadata.
	fetched := len(records)
	reportedTotal := 0
	if raw.Changelog.Total != nil {
		reportedTotal = *raw.Changelog.Total
	}
	total := fetched
	truncated := false
	if raw.Changelog.Total != nil && *raw.Changelog.Total > fetched {
		total = *raw.Changelog.Total
		truncated = true
	}
	diag := HistoryDiagnostics{
		Fetched:       fetched,
		ReportedTotal: reportedTotal,
	}

	// 6. Full-history checks (skipped when there are no records).
	authors := normalizeAuthors(opts.Authors)
	var specs []string
	var filter *fieldFilter
	if len(records) > 0 {
		historyNames := make(map[string]bool)
		for _, r := range records {
			for _, it := range r.Items {
				if k := foldKey(it.Field); k != "" {
					historyNames[k] = true
				}
			}
		}
		for _, want := range authors {
			if !anyRecordMatchesAuthor(records, want) {
				diag.UnmatchedAuthors = append(diag.UnmatchedAuthors, want)
			}
		}
		if len(opts.Fields) > 0 {
			specs = splitFieldSpecs(opts.Fields, idx, historyNames)
			filter = newFieldFilter(idx, specs)
			for _, spec := range filter.unresolved() {
				if !historyNames[foldKey(spec)] {
					diag.UnmatchedFields = append(diag.UnmatchedFields, spec)
				}
			}
			diag.AmbiguousFields = filter.ambiguous()
			diag.PseudoFieldClashes = filter.pseudoClashes()
		}
	}

	// 7. Record-level filters: time bounds and authors.
	hasTimeFilter := opts.Since != nil || opts.Until != nil
	step7 := records
	if hasTimeFilter || len(authors) > 0 {
		step7 = make([]HistoryRecord, 0, len(records))
		for _, r := range records {
			if hasTimeFilter {
				if !r.createdOK {
					diag.UnparsedDates++
					continue
				}
				if opts.Since != nil && !opts.Since.AllowsSince(r.createdAt) {
					continue
				}
				if opts.Until != nil && !opts.Until.AllowsUntil(r.createdAt) {
					continue
				}
			}
			if len(authors) > 0 && !authorMatchesAny(r.Author, authors) {
				continue
			}
			step7 = append(step7, r)
		}
	}

	// 8. Item-level field filter and shared/renamed-field diagnostics.
	finalRecords := step7
	if len(specs) > 0 {
		finalRecords = make([]HistoryRecord, 0, len(step7))
		sharedSeen := make(map[string]struct{})
		var shared []SharedName
		orphanSeen := make(map[string]struct{})
		var orphans []OrphanNameMatch
		wantsRename := filter.wantsRenameHint()
		unknownSeen := make(map[string]struct{})
		var unknown []string

		for _, r := range step7 {
			kept := make([]HistoryItem, 0, len(r.Items))
			for _, it := range r.Items {
				if filter.matches(it) {
					kept = append(kept, it)
					if it.FieldType == "custom" && it.FieldID == "" && !it.serverFieldID {
						if ids := idx.sharedCustomIDs(it.Field); ids != nil {
							k := foldKey(it.Field)
							if _, dup := sharedSeen[k]; !dup {
								sharedSeen[k] = struct{}{}
								shared = append(shared, SharedName{
									Name:     it.Field,
									FieldIDs: ids,
								})
							}
						}
					}
					continue
				}
				if rule := filter.orphanRule(it, idx); rule != nil {
					kept = append(kept, it)
					if _, dup := orphanSeen[rule.spec]; !dup {
						orphanSeen[rule.spec] = struct{}{}
						ids := make([]string, 0, len(rule.candidates))
						for _, c := range rule.candidates {
							ids = append(ids, c.ID)
						}
						slices.Sort(ids)
						orphans = append(orphans, OrphanNameMatch{
							Spec:     rule.spec,
							FieldIDs: ids,
						})
					}
					continue
				}
				if wantsRename && it.FieldType == "custom" {
					k := foldKey(it.Field)
					if k != "" && k != "epic child" && !idx.isCurrentCustomName(it.Field) {
						if _, dup := unknownSeen[k]; !dup {
							unknownSeen[k] = struct{}{}
							unknown = append(unknown, it.Field)
						}
					}
				}
			}
			if len(kept) > 0 {
				r.Items = kept
				finalRecords = append(finalRecords, r)
			}
		}
		if len(shared) > 0 {
			slices.SortFunc(shared, func(a, b SharedName) int { return cmp.Compare(a.Name, b.Name) })
			diag.SharedNames = shared
		}
		if len(orphans) > 0 {
			slices.SortFunc(orphans, func(a, b OrphanNameMatch) int { return cmp.Compare(a.Spec, b.Spec) })
			diag.OrphanNameMatches = orphans
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			diag.UnknownCustomNames = unknown
		}
	}

	// 9. Finalize counts and non-nil slices.
	if finalRecords == nil {
		finalRecords = []HistoryRecord{}
	}
	issueKey := strings.TrimSpace(raw.Key)
	if issueKey == "" {
		issueKey = key
	}
	return &IssueHistory{
		Key:         issueKey,
		Summary:     raw.Fields.Summary,
		Total:       total,
		Shown:       len(finalRecords),
		Truncated:   truncated,
		Histories:   finalRecords,
		Diagnostics: diag,
	}, nil
}

func historyValue(v any) string {
	if f, ok := v.(float64); ok && f != float64(int64(f)) {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return stringifyAny(v)
}

func normalizeAuthors(raw []string) []string {
	var out []string
	seen := make(map[string]struct{}, len(raw))
	for _, v := range raw {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		k := foldKey(trimmed)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func authorMatches(u *User, want string) bool {
	if u == nil || want == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(u.Username), want) ||
		strings.EqualFold(strings.TrimSpace(u.Key), want) ||
		strings.EqualFold(strings.TrimSpace(u.DisplayName), want)
}

func authorMatchesAny(u *User, wants []string) bool {
	for _, want := range wants {
		if authorMatches(u, want) {
			return true
		}
	}
	return false
}

func anyRecordMatchesAuthor(records []HistoryRecord, want string) bool {
	for _, r := range records {
		if authorMatches(r.Author, want) {
			return true
		}
	}
	return false
}
