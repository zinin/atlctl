package convert

// confluenceEmoticons maps Confluence ac:emoticon ac:name values to Unicode emoji (§12.2).
var confluenceEmoticons = map[string]string{
	"smile":          "🙂",
	"sad":            "🙁",
	"cheeky":         "😛",
	"laugh":          "😀",
	"wink":           "😉",
	"thumbs-up":      "👍",
	"thumbs-down":    "👎",
	"information":    "ℹ️",
	"tick":           "✅",
	"cross":          "❌",
	"warning":        "⚠️",
	"plus":           "➕",
	"minus":          "➖",
	"question":       "❓",
	"light-on":       "💡",
	"light-off":      "💡",
	"yellow-star":    "⭐",
	"red-star":       "⭐",
	"green-star":     "⭐",
	"blue-star":      "⭐",
	"heart":          "❤️",
	"broken-heart":   "💔",
	"blue-star-72":   "⭐",
	"hipchat":        "💬",
	"green-tick":     "✅",
	"red-cross":      "❌",
	"exclamation":    "❗",
}

func renderEmoticon(name string) string {
	if emoji, ok := confluenceEmoticons[name]; ok {
		return emoji
	}
	if name == "" {
		return ""
	}
	return ":" + name + ":"
}
