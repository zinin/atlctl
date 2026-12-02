package convert

import "strings"

// confluenceCodeLanguages maps lowercase language tokens and common aliases
// to Confluence Data Center 10.2 Code Block macro language parameters (§12.3, §20.4).
var confluenceCodeLanguages = map[string]string{
	// Canonical names
	"actionscript3": "actionscript3",
	"applescript":   "applescript",
	"bash":          "bash",
	"c":             "c",
	"coldfusion":    "coldfusion",
	"cpp":           "cpp",
	"csharp":        "csharp",
	"css":           "css",
	"delphi":        "delphi",
	"diff":          "diff",
	"erlang":        "erlang",
	"go":            "go",
	"groovy":        "groovy",
	"html":          "html",
	"java":          "java",
	"javafx":        "javafx",
	"javascript":    "javascript",
	"json":          "json",
	"kotlin":        "kotlin",
	"none":          "none",
	"perl":          "perl",
	"php":           "php",
	"powershell":    "powershell",
	"python":        "python",
	"ruby":          "ruby",
	"rust":          "rust",
	"sass":          "sass",
	"scala":         "scala",
	"sql":           "sql",
	"swift":         "swift",
	"text":          "text",
	"typescript":    "typescript",
	"vb":            "vb",
	"xml":           "xml",
	"yaml":          "yaml",

	// Common synonyms
	"as3":          "actionscript3",
	"sh":           "bash",
	"shell":        "bash",
	"zsh":          "bash",
	"console":      "bash",
	"shellsession": "bash",
	"c++":          "cpp",
	"cc":           "cpp",
	"cxx":          "cpp",
	"hpp":          "cpp",
	"c#":           "csharp",
	"cs":           "csharp",
	"cf":           "coldfusion",
	"cfm":          "coldfusion",
	"pas":          "delphi",
	"pascal":       "delphi",
	"patch":        "diff",
	"erl":          "erlang",
	"golang":       "go",
	"htm":          "html",
	"xhtml":        "xml",
	"html/xml":     "xml",
	"jfx":          "javafx",
	"js":           "javascript",
	"jsx":          "javascript",
	"mjs":          "javascript",
	"cjs":          "javascript",
	"node":         "javascript",
	"kt":           "kotlin",
	"kts":          "kotlin",
	"pl":           "perl",
	"ps":           "powershell",
	"ps1":          "powershell",
	"pwsh":         "powershell",
	"py":           "python",
	"py3":          "python",
	"python3":      "python",
	"rb":           "ruby",
	"rs":           "rust",
	"scss":         "sass",
	"mysql":        "sql",
	"postgres":     "sql",
	"postgresql":   "sql",
	"plsql":        "sql",
	"tsql":         "sql",
	"sqlite":       "sql",
	"plain":        "text",
	"plaintext":    "text",
	"txt":          "text",
	"ts":           "typescript",
	"tsx":          "typescript",
	"vbnet":        "vb",
	"vb.net":       "vb",
	"yml":          "yaml",
}

// NormalizeCodeLanguage maps a Markdown code fence language info string to a
// Confluence Code Block macro language parameter. Returns ("", false) for empty
// or unsupported languages so callers omit the language parameter (§12.3).
func NormalizeCodeLanguage(lang string) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(lang))
	if len(fields) == 0 {
		return "", false
	}
	key := strings.ToLower(fields[0])
	if canonical, ok := confluenceCodeLanguages[key]; ok {
		return canonical, true
	}
	return "", false
}
