package jira

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func loadHistoryIndex(t *testing.T) *fieldIndex {
	t.Helper()
	var fs []Field
	if err := json.Unmarshal(readFixture(t, "history_fields.json"), &fs); err != nil {
		t.Fatal(err)
	}
	return newFieldIndex(fs)
}

func TestDeriveHistoryFieldID(t *testing.T) {
	x := loadHistoryIndex(t)
	cases := []struct{ typ, name, server, want string }{
		{"jira", "status", "", "status"},
		{"jira", "Status", "", "status"},
		{"jira", "fixversions", "", "fixVersions"},
		{"jira", "Fix Version", "", "fixVersions"},
		{"jira", "Version", "", "versions"},
		{"jira", "Component", "", "components"},
		{"jira", "Link", "", "issuelinks"},
		{"jira", "Key", "", "issuekey"},
		{"jira", "WorklogId", "", "worklog"},
		{"jira", "WorklogTimeSpent", "", "worklog"},
		{"jira", "environment", "", "environment"},
		{"jira", "Workflow", "", ""},
		{"jira", "customfield_10104", "", ""},
		{"custom", "Sprint", "", "customfield_10104"},
		{"custom", "environment", "", "customfield_10700"},
		{"custom", "status", "", ""},
		{"custom", "Team", "", ""},
		{"custom", "Old Due Window", "", ""},
		{"custom", "Epic Child", "", ""},
		{"custom", "готовность, %", "", "customfield_10800"},
		{"custom", "Old Due Window", "customfield_10500", "customfield_10500"},
	}
	for _, tc := range cases {
		if got := x.deriveFieldID(tc.typ, tc.name, tc.server); got != tc.want {
			t.Fatalf("deriveFieldID(%q, %q, %q) = %q, want %q", tc.typ, tc.name, tc.server, got, tc.want)
		}
	}
}

func TestFieldCandidates(t *testing.T) {
	x := loadHistoryIndex(t)
	ids := func(fs []Field) []string {
		out := []string{}
		for _, f := range fs {
			out = append(out, f.ID)
		}
		return out
	}
	cases := map[string][]string{
		"environment":       {"environment"},
		"customfield_10700": {"customfield_10700"},
		"CUSTOMFIELD_10700": {"customfield_10700"},
		"Environment":       {"customfield_10700", "environment"},
		"Status":            {"status"},
		"fix version/s":     {"fixVersions"},
		"fixversions":       {"fixVersions"},
		"Team":              {"customfield_10601", "customfield_10602"},
		"Link":              {},
		"Nope":              {},
	}
	for spec, want := range cases {
		if got := ids(x.candidates(spec)); !slices.Equal(got, want) {
			t.Fatalf("candidates(%q) = %v, want %v", spec, got, want)
		}
	}
}

func TestFieldIndexCustomNameHelpers(t *testing.T) {
	x := loadHistoryIndex(t)
	if !x.isCurrentCustomName("Sprint") || !x.isCurrentCustomName("sprint") || !x.isCurrentCustomName("Team") || !x.isCurrentCustomName("Environment") || !x.isCurrentCustomName("готовность, %") {
		t.Fatal("expected current custom names to match case-insensitively")
	}
	if x.isCurrentCustomName("Summary") || x.isCurrentCustomName("Status") || x.isCurrentCustomName("Old Due Window") || x.isCurrentCustomName("") {
		t.Fatal("system-only, unknown, or empty names must not be current custom names")
	}
	if got := x.sharedCustomIDs("Team"); !slices.Equal(got, []string{"customfield_10601", "customfield_10602"}) {
		t.Fatalf("sharedCustomIDs(Team) = %v", got)
	}
	if got := x.sharedCustomIDs("team"); !slices.Equal(got, []string{"customfield_10601", "customfield_10602"}) {
		t.Fatalf("sharedCustomIDs(team) = %v", got)
	}
	for _, name := range []string{"Sprint", "Environment", "Summary", "Old Due Window", ""} {
		if got := x.sharedCustomIDs(name); got != nil {
			t.Fatalf("sharedCustomIDs(%q) = %v, want nil", name, got)
		}
	}
}

func TestIsHistoryKnownName(t *testing.T) {
	known := []string{
		"Fix Version", "version", "COMPONENT", "Link", "Key", "WorklogId", "WorklogTimeSpent",
		"Workflow", "RemoteIssueLink", "ProjectImport", "Epic Child", "  epic child  ",
	}
	for _, s := range known {
		if !isHistoryKnownName(s) {
			t.Fatalf("isHistoryKnownName(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "status", "Fix Version/s", "Sprint", "Old Due Window"} {
		if isHistoryKnownName(s) {
			t.Fatalf("isHistoryKnownName(%q) = true, want false", s)
		}
	}
}

func TestSplitFieldSpecs(t *testing.T) {
	x := loadHistoryIndex(t)
	hist := map[string]bool{"old due window": true, "team": true, "old, name": true}
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"Готовность, %"}, []string{"Готовность, %"}},
		{[]string{"Old, Name"}, []string{"Old, Name"}},
		{[]string{"status,Sprint"}, []string{"status", "Sprint"}},
		{[]string{" status , ", "Status"}, []string{"status"}},
		{[]string{"environment", "Environment"}, []string{"environment", "Environment"}},
		{[]string{"environment,Environment"}, []string{"environment", "Environment"}},
		{[]string{"Environment", "environment"}, []string{"Environment", "environment"}},
		{[]string{"ENVIRONMENT", "Environment"}, []string{"ENVIRONMENT"}},
		{[]string{"customfield_10700", "CUSTOMFIELD_10700"}, []string{"customfield_10700"}},
		{[]string{"Old Due Window,Due Window"}, []string{"Old Due Window", "Due Window"}},
		{[]string{"Foo, Bar"}, []string{"Foo", "Bar"}},
		{[]string{"", " , "}, []string{}},
	}
	for _, tc := range cases {
		got := splitFieldSpecs(tc.in, x, hist)
		if got == nil {
			got = []string{}
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("splitFieldSpecs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFieldFilterMatchesByCategory(t *testing.T) {
	x := loadHistoryIndex(t)
	item := func(typ, name, id string) HistoryItem { return HistoryItem{FieldType: typ, Field: name, FieldID: id} }
	all := []HistoryItem{
		item("jira", "environment", "environment"), item("custom", "Environment", "customfield_10700"),
		item("custom", "Team", ""), item("jira", "WorklogId", "worklog"), item("jira", "WorklogTimeSpent", "worklog"),
		item("jira", "Fix Version", "fixVersions"), item("jira", "Link", "issuelinks"),
		item("custom", "Old Due Window", ""), item("custom", "Due Window", "customfield_10500"), item("jira", "Workflow", ""),
	}
	cases := []struct {
		specs []string
		want  []string
	}{
		{[]string{"customfield_10700"}, []string{"Environment"}},
		{[]string{"environment"}, []string{"environment"}},
		{[]string{"Environment"}, []string{"environment", "Environment"}},
		{[]string{"customfield_10601"}, []string{"Team"}},
		{[]string{"Team"}, []string{"Team"}},
		{[]string{"worklog"}, []string{"WorklogId", "WorklogTimeSpent"}},
		{[]string{"Log Work"}, []string{"WorklogId", "WorklogTimeSpent"}},
		{[]string{"WorklogTimeSpent"}, []string{"WorklogTimeSpent"}},
		{[]string{"fixVersions"}, []string{"Fix Version"}},
		{[]string{"Fix Version/s"}, []string{"Fix Version"}},
		{[]string{"Fix Version"}, []string{"Fix Version"}},
		{[]string{"issuelinks"}, []string{"Link"}},
		{[]string{"Link"}, []string{"Link"}},
		{[]string{"Old Due Window"}, []string{"Old Due Window"}},
		{[]string{"customfield_10500"}, []string{"Due Window"}},
		{[]string{"Workflow"}, []string{"Workflow"}},
		{[]string{"status"}, []string{}},
	}
	for _, tc := range cases {
		f := newFieldFilter(x, tc.specs)
		got := []string{}
		for _, it := range all {
			if f.matches(it) {
				got = append(got, it.Field)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("specs %q matched %q, want %q", tc.specs, got, tc.want)
		}
	}

	// Server-provided fieldId disambiguates shared custom names and matches renamed custom fields by ID.
	team10601 := HistoryItem{FieldType: "custom", Field: "Team", FieldID: "customfield_10601", serverFieldID: true}
	if !team10601.serverFieldID {
		t.Fatal("expected serverFieldID to be true")
	}
	if !newFieldFilter(x, []string{"customfield_10601"}).matches(team10601) {
		t.Fatal("customfield_10601 must match server-tagged Team item")
	}
	if newFieldFilter(x, []string{"customfield_10602"}).matches(team10601) {
		t.Fatal("customfield_10602 must not match Team item explicitly tagged as customfield_10601")
	}
	renamedWithID := HistoryItem{FieldType: "custom", Field: "Old Due Window", FieldID: "customfield_10500", serverFieldID: true}
	if !newFieldFilter(x, []string{"customfield_10500"}).matches(renamedWithID) {
		t.Fatal("customfield_10500 must match renamed item with server fieldId")
	}
}

func TestFieldFilterDiagnostics(t *testing.T) {
	x := loadHistoryIndex(t)
	f := newFieldFilter(x, []string{"Environment", "Team", "Typo", "Workflow"})
	wantAmb := []AmbiguousSpec{{Spec: "Environment", FieldIDs: []string{"customfield_10700", "environment"}}}
	if got := f.ambiguous(); !reflect.DeepEqual(got, wantAmb) {
		t.Fatalf("ambiguous() = %+v, want %+v", got, wantAmb)
	}
	if got := f.unresolved(); !slices.Equal(got, []string{"Typo"}) {
		t.Fatalf("unresolved() = %q", got)
	}
	if !f.wantsRenameHint() {
		t.Fatal("custom candidate or unresolved spec must want the rename hint")
	}
	if !newFieldFilter(x, []string{"Sprint"}).wantsRenameHint() {
		t.Fatal("custom-only spec must want the rename hint")
	}
	if !newFieldFilter(x, []string{"Typo"}).wantsRenameHint() {
		t.Fatal("unresolved-only spec must want the rename hint")
	}
	g := newFieldFilter(x, []string{"status", "Workflow", "Epic Child"})
	if g.wantsRenameHint() || g.unresolved() != nil || g.ambiguous() != nil {
		t.Fatalf("system-only specs need no diagnostics: %+v %+v %v", g.unresolved(), g.ambiguous(), g.wantsRenameHint())
	}

	// Custom field named after a Jira history service name (e.g. "Link") mixes system and custom items.
	customLinkIdx := newFieldIndex([]Field{
		{ID: "issuelinks", Name: "Linked Issues", Custom: false},
		{ID: "customfield_10900", Name: "Link", Custom: true},
	})
	lf := newFieldFilter(customLinkIdx, []string{"Link"})
	sysLink := HistoryItem{FieldType: "jira", Field: "Link", FieldID: "issuelinks"}
	customLink := HistoryItem{FieldType: "custom", Field: "Link", FieldID: "customfield_10900"}
	if !lf.matches(sysLink) || !lf.matches(customLink) {
		t.Fatal("Link filter must match both system Link and custom Link")
	}
	wantLinkAmb := []AmbiguousSpec{{Spec: "Link", FieldIDs: []string{"customfield_10900", "issuelinks"}}}
	if got := lf.ambiguous(); !reflect.DeepEqual(got, wantLinkAmb) {
		t.Fatalf("Link ambiguous() = %+v, want %+v", got, wantLinkAmb)
	}
	if got := newFieldFilter(customLinkIdx, []string{"customfield_10900"}).ambiguous(); got != nil {
		t.Fatalf("exact custom ID must not be ambiguous: %+v", got)
	}
	if got := newFieldFilter(customLinkIdx, []string{"issuelinks"}).ambiguous(); got != nil {
		t.Fatalf("exact system ID must not be ambiguous: %+v", got)
	}
	if got := newFieldFilter(x, []string{"Link"}).ambiguous(); got != nil {
		t.Fatalf("history system name without custom collision must not be ambiguous: %+v", got)
	}
}

func TestHistoryTypesJSONContract(t *testing.T) {
	ts := time.Date(2026, 12, 1, 9, 12, 45, 0, time.FixedZone("", 3*3600))
	rec := HistoryRecord{
		ID:        "10001",
		Created:   "2026-12-01T09:12:45+03:00",
		Author:    nil,
		Items:     []HistoryItem{{Field: "status", FieldID: "status", FieldType: "jira", From: "1", FromString: "Open", To: "3", ToString: "Done", serverFieldID: true}},
		createdAt: ts,
		createdOK: true,
	}
	if !rec.createdOK || !rec.createdAt.Equal(ts) {
		t.Fatalf("internal parsed timestamp fields not preserved: %+v", rec)
	}
	h := IssueHistory{
		Key:       "PROJ-1",
		Summary:   "Test",
		Total:     1,
		Shown:     1,
		Histories: []HistoryRecord{rec},
		Diagnostics: HistoryDiagnostics{
			Fetched:         1,
			UnmatchedFields: []string{"Typo"},
		},
	}
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["Diagnostics"]; ok {
		t.Fatalf("Diagnostics must be omitted from JSON: %s", b)
	}
	if _, ok := m["diagnostics"]; ok {
		t.Fatalf("diagnostics must be omitted from JSON: %s", b)
	}
	if _, ok := m["truncated"]; ok {
		t.Fatalf("truncated=false must be omitted: %s", b)
	}
	item := m["histories"].([]any)[0].(map[string]any)["items"].([]any)[0].(map[string]any)
	for _, k := range []string{"field", "field_id", "field_type", "from", "from_string", "to", "to_string"} {
		if _, ok := item[k]; !ok {
			t.Fatalf("HistoryItem JSON missing %q: %s", k, b)
		}
	}

	h.Truncated = true
	b2, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var m2 map[string]any
	if err := json.Unmarshal(b2, &m2); err != nil {
		t.Fatal(err)
	}
	if m2["truncated"] != true {
		t.Fatalf("truncated=true must be serialized: %s", b2)
	}
}

func TestFoldKeyEqualFoldSemantics(t *testing.T) {
	pairs := []struct {
		a, b string
		want bool
	}{
		{"ΟΔΟΣ", "οδος", true},
		{"ſtatus", "Status", true},
		{"\u212A", "k", true},
		{"Готовность", "ГОТОВНОСТЬ", true},
		{"İ", "i", false},
		{"ı", "i", false},
		{"Fix Version", "fix version", true},
	}
	for _, tc := range pairs {
		got := foldKey(tc.a) == foldKey(tc.b)
		equalFold := strings.EqualFold(tc.a, tc.b)
		if got != equalFold || got != tc.want {
			t.Fatalf("foldKey(%q)==foldKey(%q) is %v (EqualFold=%v, want=%v)", tc.a, tc.b, got, equalFold, tc.want)
		}
	}
	for k := range historySystemNameToID {
		if got := foldKey(k); got != k {
			t.Fatalf("historySystemNameToID key %q folded to %q", k, got)
		}
	}
	for k := range historyPseudoFields {
		if got := foldKey(k); got != k {
			t.Fatalf("historyPseudoFields key %q folded to %q", k, got)
		}
	}
	idx := newFieldIndex([]Field{{ID: "customfield_20001", Name: "ΟΔΟΣ", Custom: true}})
	found := idx.lookupByName("οδος")
	if len(found) != 1 || found[0].ID != "customfield_20001" {
		t.Fatalf("lookupByName(\"οδος\") = %+v, want customfield_20001", found)
	}
}

func TestFieldFilterPseudoClashes(t *testing.T) {
	fields := []Field{
		{ID: "customfield_10900", Name: "Workflow", Custom: true},
		{ID: "customfield_10901", Name: "Epic Child", Custom: true},
		{ID: "status", Name: "Status"},
	}
	statusOnly := []Field{
		{ID: "status", Name: "Status"},
	}
	cases := []struct {
		name   string
		fields []Field
		specs  []string
		want   []PseudoFieldClash
	}{
		{"Workflow clashes", fields, []string{"Workflow"}, []PseudoFieldClash{{Spec: "Workflow", FieldIDs: []string{"customfield_10900"}}}},
		{"workflow folded clashes", fields, []string{"workflow"}, []PseudoFieldClash{{Spec: "workflow", FieldIDs: []string{"customfield_10900"}}}},
		{"exact custom ID", fields, []string{"customfield_10900"}, nil},
		{"Epic Child ignored", fields, []string{"Epic Child"}, nil},
		{"ordinary system field", fields, []string{"Status"}, nil},
		{"Workflow without custom collision", statusOnly, []string{"Workflow"}, nil},
	}
	for _, tc := range cases {
		got := newFieldFilter(newFieldIndex(tc.fields), tc.specs).pseudoClashes()
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: pseudoClashes() = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestFieldFilterBuiltinSystemIDsWithoutFieldMetadata(t *testing.T) {
	// Ensure historySystemIDByFold stays in sync with historySystemNameToID values.
	wantIDs := map[string]bool{}
	for _, id := range historySystemNameToID {
		wantIDs[id] = true
		if got, ok := historySystemIDByFold[foldKey(id)]; !ok || got != id {
			t.Fatalf("historySystemIDByFold missing %q (got %q, ok=%v)", id, got, ok)
		}
	}
	if len(historySystemIDByFold) != len(wantIDs) {
		t.Fatalf("historySystemIDByFold has %d entries, want %d", len(historySystemIDByFold), len(wantIDs))
	}

	// Empty field metadata: /rest/api/2/field omits components, versions, fixVersions, issuelinks, issuekey, worklog.
	emptyIdx := newFieldIndex(nil)
	items := []HistoryItem{
		{FieldType: "jira", Field: "Component", FieldID: "components"},
		{FieldType: "jira", Field: "Version", FieldID: "versions"},
		{FieldType: "jira", Field: "Fix Version", FieldID: "fixVersions"},
		{FieldType: "jira", Field: "Link", FieldID: "issuelinks"},
		{FieldType: "jira", Field: "Key", FieldID: "issuekey"},
		{FieldType: "jira", Field: "WorklogId", FieldID: "worklog"},
		{FieldType: "jira", Field: "WorklogTimeSpent", FieldID: "worklog"},
		{FieldType: "custom", Field: "Component", FieldID: ""},
	}
	cases := []struct {
		spec string
		want []string
	}{
		{"components", []string{"Component"}},
		{"COMPONENTS", []string{"Component"}},
		{"versions", []string{"Version"}},
		{"fixVersions", []string{"Fix Version"}},
		{"fixversions", []string{"Fix Version"}},
		{"issuelinks", []string{"Link"}},
		{"issuekey", []string{"Key"}},
		{"worklog", []string{"WorklogId", "WorklogTimeSpent"}},
	}
	for _, tc := range cases {
		f := newFieldFilter(emptyIdx, []string{tc.spec})
		got := []string{}
		for _, it := range items {
			if f.matches(it) {
				got = append(got, it.Field)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("spec %q matched %q, want %q", tc.spec, got, tc.want)
		}
		if f.unresolved() != nil {
			t.Fatalf("spec %q must not be unresolved: %q", tc.spec, f.unresolved())
		}
		if f.wantsRenameHint() {
			t.Fatalf("system built-in ID %q must not want rename hint", tc.spec)
		}
	}

	// Custom field named "Worklog" when system worklog is absent from /field:
	// exact ID "worklog" stays strict; mixed-case "Worklog" matches both and flags ambiguity.
	customWorklogIdx := newFieldIndex([]Field{
		{ID: "customfield_10990", Name: "Worklog", Custom: true},
	})
	sysWorklog := HistoryItem{FieldType: "jira", Field: "WorklogId", FieldID: "worklog"}
	customWorklog := HistoryItem{FieldType: "custom", Field: "Worklog", FieldID: "customfield_10990"}

	strict := newFieldFilter(customWorklogIdx, []string{"worklog"})
	if !strict.matches(sysWorklog) || strict.matches(customWorklog) {
		t.Fatal("exact built-in ID worklog must match only system worklog items")
	}
	if strict.ambiguous() != nil {
		t.Fatalf("exact built-in ID worklog must not be ambiguous: %+v", strict.ambiguous())
	}

	broad := newFieldFilter(customWorklogIdx, []string{"Worklog"})
	if !broad.matches(sysWorklog) || !broad.matches(customWorklog) {
		t.Fatal("mixed-case Worklog must match both system worklog and custom Worklog")
	}
	wantAmb := []AmbiguousSpec{{Spec: "Worklog", FieldIDs: []string{"customfield_10990", "worklog"}}}
	if got := broad.ambiguous(); !reflect.DeepEqual(got, wantAmb) {
		t.Fatalf("Worklog ambiguous() = %+v, want %+v", got, wantAmb)
	}
	if got := splitFieldSpecs([]string{"worklog", "Worklog"}, customWorklogIdx, nil); !slices.Equal(got, []string{"worklog", "Worklog"}) {
		t.Fatalf("splitFieldSpecs(worklog, Worklog) = %q, want both preserved", got)
	}

	// Strict field index lookup (used by resolveFieldSpecs for issue get / search) stays unchanged.
	if _, ok := emptyIdx.lookupByID("components"); ok {
		t.Fatal("fieldIndex.lookupByID must not fabricate fields absent from /rest/api/2/field")
	}
}
