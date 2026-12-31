package main

import (
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/completion"
)

type navigatorEntry struct {
	key         string
	tokens      []string
	doc         completion.DocEntry
	provider    bool
	rootAliases []string
}

type navigatorCatalog struct {
	entries   map[string]*navigatorEntry
	ordered   []*navigatorEntry
	roots     []*navigatorEntry
	children  map[string][]*navigatorEntry
	providers int
}

// The existing command/documentation registry remains the only command list.
// Narrative examples, placeholders and free-form launch syntax are not routes.
func loadNavigatorCatalog() *navigatorCatalog {
	catalog := &navigatorCatalog{entries: map[string]*navigatorEntry{}, children: map[string][]*navigatorEntry{}}
	providerRoots := map[string]bool{}
	for _, root := range completion.RootHelpEntries() {
		providerRoots[root.Name] = root.Provider
	}
	for _, doc := range completion.DocumentationEntries() {
		words := strings.Fields(doc.Path)
		if len(words) < 2 || words[0] != "aih" {
			continue
		}
		valid := true
		for _, word := range words[1:] {
			if !navigatorLiteralToken(word) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		key := strings.Join(words[1:], " ")
		if catalog.entries[key] != nil {
			continue
		}
		entry := &navigatorEntry{key: key, tokens: append([]string(nil), words[1:]...), doc: doc, provider: providerRoots[words[1]]}
		catalog.entries[key] = entry
		catalog.ordered = append(catalog.ordered, entry)
	}
	for _, root := range completion.RootHelpEntries() {
		entry := catalog.entries[root.Name]
		if entry == nil {
			continue
		}
		entry.rootAliases = append([]string(nil), root.Aliases...)
		catalog.roots = append(catalog.roots, entry)
		if root.Provider {
			catalog.providers++
		}
	}
	for _, entry := range catalog.ordered {
		if len(entry.tokens) > 1 {
			parent := strings.Join(entry.tokens[:len(entry.tokens)-1], " ")
			catalog.children[parent] = append(catalog.children[parent], entry)
		}
	}
	return catalog
}

func navigatorLiteralToken(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r != '-' && r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
