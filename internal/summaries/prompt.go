package summaries

import "strings"

// summaryUnit names a language and its summary unit for the prompt: a Go
// package, a C# namespace or a Python module. An empty or unknown language
// is treated as Go, the pre-multi-language behaviour.
func summaryUnit(language string) (lang, unit, label string) {
	switch language {
	case "csharp":
		return "C#", "namespace", "Namespace"
	case "python":
		return "Python", "module", "Module"
	default:
		return "Go", "package", "Package"
	}
}

// BuildPackageSummaryPrompt constructs the LLM prompt used to summarise a
// package of language ("go", "csharp" or "python"; "" means Go) given its
// name and exported symbol signatures. The prompt names the language and its
// unit (Go package, C# namespace, Python module); the Go prompt is unchanged
// from before multi-language support.
func BuildPackageSummaryPrompt(language, packageName string, exportedSymbols []string) string {
	lang, unit, label := summaryUnit(language)
	var b strings.Builder
	b.WriteString("You are a " + lang + " " + unit + " documentation expert. Given the following exported symbols from a " + lang + " " + unit + ", write a 2-4 sentence summary of what this " + unit + " does, when a developer would use it, and its main responsibilities.\n\n")
	b.WriteString(label + ": ")
	b.WriteString(packageName)
	b.WriteString("\n\nExported symbols:\n")
	for _, sym := range exportedSymbols {
		b.WriteString(sym)
		b.WriteString("\n")
	}
	b.WriteString("\nWrite a concise summary focused on purpose and usage, not implementation details.")
	return b.String()
}
