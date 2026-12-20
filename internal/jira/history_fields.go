package jira

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

var historySystemNameToID = map[string]string{
	"fix version":      "fixVersions",
	"version":          "versions",
	"component":        "components",
	"link":             "issuelinks",
	"key":              "issuekey",
	"worklogid":        "worklog",
	"worklogtimespent": "worklog",
}

var historySystemIDByFold = map[string]string{
	"fixversions": "fixVersions",
	"versions":    "versions",
	"components":  "components",
	"issuelinks":  "issuelinks",
	"issuekey":    "issuekey",
	"worklog":     "worklog",
}

var historyPseudoFields = map[string]bool{
	"workflow":        true,
	"remoteissuelink": true,
	"projectimport":   true,
	"epic child":      true,
}

func foldKey(s string) string {
	return strings.Map(foldRune, strings.TrimSpace(s))
}

func foldRune(r rune) rune {
	minAny := r
	minLower := rune(-1)
	if unicode.IsLower(r) {
		minLower = r
	}
	for cur := unicode.SimpleFold(r); cur != r; cur = unicode.SimpleFold(cur) {
		if cur < minAny {
			minAny = cur
		}
		if unicode.IsLower(cur) && (minLower < 0 || cur < minLower) {
			minLower = cur
		}
	}
	if minLower >= 0 {
		return minLower
	}
	return minAny
}

func isHistoryKnownName(spec string) bool {
	k := foldKey(spec)
	if _, ok := historySystemNameToID[k]; ok {
		return true
	}
	return historyPseudoFields[k]
}

type fieldIndex struct {
	byExactID        map[string]Field
	byFoldID         map[string][]Field
	byFoldName       map[string][]Field
	systemByFoldID   map[string]Field
	customByFoldName map[string][]Field
}

func newFieldIndex(fields []Field) *fieldIndex {
	x := &fieldIndex{
		byExactID:        make(map[string]Field, len(fields)),
		byFoldID:         make(map[string][]Field, len(fields)),
		byFoldName:       make(map[string][]Field, len(fields)),
		systemByFoldID:   make(map[string]Field, len(fields)),
		customByFoldName: make(map[string][]Field, len(fields)),
	}
	sorted := append([]Field(nil), fields...)
	slices.SortFunc(sorted, func(a, b Field) int { return cmp.Compare(a.ID, b.ID) })
	seenID := make(map[string]struct{}, len(sorted))
	for _, f := range sorted {
		if strings.TrimSpace(f.ID) == "" {
			continue
		}
		if _, dup := seenID[f.ID]; dup {
			continue
		}
		seenID[f.ID] = struct{}{}
		x.byExactID[f.ID] = f

		fid := foldKey(f.ID)
		x.byFoldID[fid] = append(x.byFoldID[fid], f)
		if !f.Custom {
			if _, exists := x.systemByFoldID[fid]; !exists {
				x.systemByFoldID[fid] = f
			}
		}

		fname := foldKey(f.Name)
		if fname != "" {
			x.byFoldName[fname] = append(x.byFoldName[fname], f)
			if f.Custom {
				x.customByFoldName[fname] = append(x.customByFoldName[fname], f)
			}
		}
	}
	return x
}

func (x *fieldIndex) lookupByID(spec string) (Field, bool) {
	if x == nil {
		return Field{}, false
	}
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return Field{}, false
	}
	if f, ok := x.byExactID[trimmed]; ok {
		return f, true
	}
	if fs := x.byFoldID[foldKey(trimmed)]; len(fs) > 0 {
		return fs[0], true
	}
	return Field{}, false
}

func (x *fieldIndex) lookupByName(spec string) []Field {
	if x == nil {
		return nil
	}
	k := foldKey(spec)
	if k == "" {
		return nil
	}
	fs := x.byFoldName[k]
	if len(fs) == 0 {
		return nil
	}
	return append([]Field(nil), fs...)
}

func (x *fieldIndex) deriveFieldID(fieldType, name, serverID string) string {
	if s := strings.TrimSpace(serverID); s != "" {
		return s
	}
	k := foldKey(name)
	if k == "" {
		return ""
	}
	if fieldType != "custom" {
		if id, ok := historySystemNameToID[k]; ok {
			return id
		}
		if x == nil {
			return ""
		}
		if f, ok := x.byExactID[strings.TrimSpace(name)]; ok && !f.Custom {
			return f.ID
		}
		if f, ok := x.systemByFoldID[k]; ok {
			return f.ID
		}
		return ""
	}
	if x == nil {
		return ""
	}
	if fs := x.customByFoldName[k]; len(fs) == 1 {
		return fs[0].ID
	}
	return ""
}

func (x *fieldIndex) candidates(spec string) []Field {
	if x == nil {
		return nil
	}
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil
	}
	if f, ok := x.byExactID[trimmed]; ok {
		return []Field{f}
	}
	k := foldKey(trimmed)
	idMatches := x.byFoldID[k]
	nameMatches := x.byFoldName[k]
	if len(idMatches) == 0 && len(nameMatches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(idMatches)+len(nameMatches))
	out := make([]Field, 0, len(idMatches)+len(nameMatches))
	for _, f := range idMatches {
		if _, dup := seen[f.ID]; !dup {
			seen[f.ID] = struct{}{}
			out = append(out, f)
		}
	}
	for _, f := range nameMatches {
		if _, dup := seen[f.ID]; !dup {
			seen[f.ID] = struct{}{}
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b Field) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (x *fieldIndex) isCurrentCustomName(name string) bool {
	if x == nil {
		return false
	}
	k := foldKey(name)
	if k == "" {
		return false
	}
	return len(x.customByFoldName[k]) > 0
}

func (x *fieldIndex) sharedCustomIDs(name string) []string {
	if x == nil {
		return nil
	}
	k := foldKey(name)
	if k == "" {
		return nil
	}
	fs := x.customByFoldName[k]
	if len(fs) < 2 {
		return nil
	}
	ids := make([]string, 0, len(fs))
	for _, f := range fs {
		ids = append(ids, f.ID)
	}
	return ids
}

func historyFilterCandidates(x *fieldIndex, spec string) ([]Field, bool) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, false
	}
	if x != nil {
		if f, ok := x.byExactID[trimmed]; ok {
			return []Field{f}, true
		}
	}
	k := foldKey(trimmed)
	if builtinID, ok := historySystemIDByFold[k]; ok && trimmed == builtinID {
		return []Field{{ID: builtinID}}, true
	}
	cands := x.candidates(trimmed)
	if builtinID, ok := historySystemIDByFold[k]; ok {
		hasBuiltin := false
		for _, c := range cands {
			if c.ID == builtinID {
				hasBuiltin = true
				break
			}
		}
		if !hasBuiltin {
			cands = append(cands, Field{ID: builtinID})
			slices.SortFunc(cands, func(a, b Field) int { return cmp.Compare(a.ID, b.ID) })
		}
	}
	return cands, false
}

func fieldSpecDedupKey(trimmed string, x *fieldIndex) string {
	cands, _ := historyFilterCandidates(x, trimmed)
	if len(cands) == 0 {
		return foldKey(trimmed)
	}
	var b strings.Builder
	b.WriteString(foldKey(trimmed))
	for _, c := range cands {
		b.WriteByte('\x00')
		b.WriteString(c.ID)
	}
	return b.String()
}

func splitFieldSpecs(raw []string, x *fieldIndex, historyNames map[string]bool) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(s string) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return
		}
		k := fieldSpecDedupKey(trimmed, x)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, trimmed)
	}

	for _, v := range raw {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if cands, _ := historyFilterCandidates(x, trimmed); len(cands) > 0 || isHistoryKnownName(trimmed) || historyNames[foldKey(trimmed)] {
			add(trimmed)
			continue
		}
		for _, part := range strings.Split(v, ",") {
			add(part)
		}
	}
	return out
}

type fieldRule struct {
	spec       string
	foldedSpec string
	candidates []Field
	byName     bool
	knownName  bool
	exactID    bool
}

type fieldFilter struct {
	rules []fieldRule
}

func newFieldFilter(x *fieldIndex, specs []string) *fieldFilter {
	f := &fieldFilter{
		rules: make([]fieldRule, 0, len(specs)),
	}
	for _, raw := range specs {
		spec := strings.TrimSpace(raw)
		if spec == "" {
			continue
		}
		cands, exactID := historyFilterCandidates(x, spec)
		known := isHistoryKnownName(spec)
		f.rules = append(f.rules, fieldRule{
			spec:       spec,
			foldedSpec: foldKey(spec),
			candidates: cands,
			byName:     known || len(cands) == 0,
			knownName:  known,
			exactID:    exactID,
		})
	}
	return f
}

func (f *fieldFilter) matches(it HistoryItem) bool {
	if f == nil || len(f.rules) == 0 {
		return false
	}
	itemField := foldKey(it.Field)
	isCustom := it.FieldType == "custom"
	for _, r := range f.rules {
		if r.byName && itemField != "" && itemField == r.foldedSpec {
			return true
		}
		for _, cand := range r.candidates {
			if cand.Custom {
				if isCustom && ((it.FieldID != "" && it.FieldID == cand.ID) ||
					(it.FieldID == "" && itemField != "" && itemField == foldKey(cand.Name))) {
					return true
				}
			} else {
				if !isCustom && it.FieldID != "" && it.FieldID == cand.ID {
					return true
				}
			}
		}
	}
	return false
}

func (f *fieldFilter) orphanRule(it HistoryItem, x *fieldIndex) *fieldRule {
	if f == nil || it.FieldType != "custom" || it.FieldID != "" {
		return nil
	}
	itemField := foldKey(it.Field)
	if itemField == "" || x.isCurrentCustomName(it.Field) {
		return nil
	}
	for i := range f.rules {
		r := &f.rules[i]
		if !r.byName && !r.exactID && len(r.candidates) > 0 && itemField == r.foldedSpec {
			return r
		}
	}
	return nil
}

func (f *fieldFilter) ambiguous() []AmbiguousSpec {
	if f == nil {
		return nil
	}
	var out []AmbiguousSpec
	for _, r := range f.rules {
		var hasSystem, hasCustom bool
		for _, c := range r.candidates {
			if c.Custom {
				hasCustom = true
			} else {
				hasSystem = true
			}
		}
		sysID, isHistSys := historySystemNameToID[r.foldedSpec]
		if isHistSys && hasCustom {
			hasSystem = true
		}
		if hasSystem && hasCustom {
			seen := make(map[string]struct{}, len(r.candidates)+1)
			ids := make([]string, 0, len(r.candidates)+1)
			for _, c := range r.candidates {
				if _, dup := seen[c.ID]; !dup {
					seen[c.ID] = struct{}{}
					ids = append(ids, c.ID)
				}
			}
			if isHistSys {
				if _, dup := seen[sysID]; !dup {
					seen[sysID] = struct{}{}
					ids = append(ids, sysID)
				}
			}
			slices.Sort(ids)
			out = append(out, AmbiguousSpec{
				Spec:     r.spec,
				FieldIDs: ids,
			})
		}
	}
	return out
}

func (f *fieldFilter) pseudoClashes() []PseudoFieldClash {
	if f == nil {
		return nil
	}
	var out []PseudoFieldClash
	for _, r := range f.rules {
		if !historyPseudoFields[r.foldedSpec] || r.foldedSpec == "epic child" {
			continue
		}
		seen := make(map[string]struct{}, len(r.candidates))
		var ids []string
		for _, c := range r.candidates {
			if !c.Custom {
				continue
			}
			if _, dup := seen[c.ID]; !dup {
				seen[c.ID] = struct{}{}
				ids = append(ids, c.ID)
			}
		}
		if len(ids) > 0 {
			slices.Sort(ids)
			out = append(out, PseudoFieldClash{
				Spec:     r.spec,
				FieldIDs: ids,
			})
		}
	}
	return out
}

func (f *fieldFilter) unresolved() []string {
	if f == nil {
		return nil
	}
	var out []string
	for _, r := range f.rules {
		if len(r.candidates) == 0 && !r.knownName {
			out = append(out, r.spec)
		}
	}
	return out
}

func (f *fieldFilter) wantsRenameHint() bool {
	if f == nil {
		return false
	}
	for _, r := range f.rules {
		if len(r.candidates) == 0 && !r.knownName {
			return true
		}
		for _, c := range r.candidates {
			if c.Custom {
				return true
			}
		}
	}
	return false
}
