// Package toolsearch ranks tools for a discovery query. It is a BM25 ranker,
// so a caller can find a tool by what it does instead of reading schemas one by
// one. It has no dependency and makes no model call: tool text never leaves the
// host.
package toolsearch

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
)

// DefaultLimit is the number of matches a search returns when the caller names
// no limit.
const DefaultLimit = 8

// BM25 saturation (k1) and length-normalization (b).
const (
	k1 = 1.2
	b  = 0.75
)

// Document is one tool as the ranker sees it: the fields that make up its
// search text. Parameters is the tool's JSON Schema.
type Document struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	// Namespace is the MCP server a tool belongs to, empty for a built-in
	// tool. Its description is configuration text; its instructions are live
	// server text and untrusted.
	Namespace             string
	NamespaceDescription  string
	NamespaceInstructions string
}

// Match is one ranked tool with its BM25 score.
type Match struct {
	Name  string
	Score float64
}

// Rank returns the documents whose text matches query, best first, at most
// limit of them. An empty query, a query that matches nothing, and an empty
// corpus all return no matches.
//
// The order is deterministic: terms are counted and summed in sorted order,
// and an equal score breaks on the tool name, so the same input twice gives
// byte-identical output whatever order the documents arrive in.
func Rank(query string, docs []Document, limit int) []Match {
	if limit <= 0 {
		return nil
	}
	terms := uniqueTerms(tokenize(query))
	if len(terms) == 0 || len(docs) == 0 {
		return nil
	}

	corpus := corpusOf(docs)
	if len(corpus) == 0 {
		return nil
	}
	total := 0
	for _, counts := range corpus {
		total += counts.length
	}
	// A corpus of empty documents has no useful length to normalize against,
	// so the average falls back to 1 rather than dividing by zero.
	average := float64(total) / float64(len(corpus))
	if average == 0 {
		average = 1
	}

	idf := make(map[string]float64, len(terms))
	for _, term := range terms {
		frequency := 0
		for _, counts := range corpus {
			if counts.terms[term] > 0 {
				frequency++
			}
		}
		idf[term] = math.Log1p((float64(len(corpus)) - float64(frequency) + 0.5) / (float64(frequency) + 0.5))
	}

	matches := make([]Match, 0, len(corpus))
	for _, counts := range corpus {
		score := 0.0
		for _, term := range terms {
			count := counts.terms[term]
			if count == 0 {
				continue
			}
			norm := k1 * (1 - b + b*float64(counts.length)/average)
			score += idf[term] * (float64(count) * (k1 + 1)) / (float64(count) + norm)
		}
		if score > 0 {
			matches = append(matches, Match{Name: counts.name, Score: score})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Name < matches[j].Name
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}

// termCounts is one document's indexed text: its tool name, its term counts,
// and how many terms it holds.
type termCounts struct {
	name   string
	terms  map[string]int
	length int
}

// corpusOf indexes every document once, in name order, so a duplicated name
// cannot rank twice and the caller's order cannot move a score.
func corpusOf(docs []Document) []termCounts {
	byName := make(map[string]Document, len(docs))
	for _, doc := range docs {
		if _, ok := byName[doc.Name]; ok {
			continue
		}
		byName[doc.Name] = doc
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)

	corpus := make([]termCounts, 0, len(names))
	for _, name := range names {
		tokens := tokenize(documentText(byName[name]))
		counts := termCounts{name: name, terms: make(map[string]int, len(tokens)), length: len(tokens)}
		for _, term := range tokens {
			counts.terms[term]++
		}
		corpus = append(corpus, counts)
	}
	return corpus
}

// documentText is the text one document is indexed on: the name, the name with
// `_` as spaces, the description, the schema's property names and
// descriptions, and the namespace's name, description, and instructions.
func documentText(doc Document) string {
	parts := []string{doc.Name, strings.ReplaceAll(doc.Name, "_", " "), doc.Description}
	schemaText(doc.Parameters, &parts)
	if doc.Namespace != "" {
		parts = append(parts, doc.Namespace, doc.NamespaceDescription, doc.NamespaceInstructions)
	}
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " ")
}

// schemaText appends a schema's property names and descriptions recursively:
// its description, properties, items, and union keywords. A schema that is not
// an object contributes nothing.
func schemaText(raw json.RawMessage, parts *[]string) {
	if len(raw) == 0 {
		return
	}
	var schema map[string]json.RawMessage
	if json.Unmarshal(raw, &schema) != nil {
		return
	}
	var description string
	if json.Unmarshal(schema["description"], &description) == nil && description != "" {
		*parts = append(*parts, description)
	}
	var properties map[string]json.RawMessage
	if json.Unmarshal(schema["properties"], &properties) == nil {
		names := make([]string, 0, len(properties))
		for name := range properties {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			*parts = append(*parts, name)
			schemaText(properties[name], parts)
		}
	}
	schemaText(schema["items"], parts)
	for _, keyword := range []string{"anyOf", "oneOf", "allOf"} {
		var variants []json.RawMessage
		if json.Unmarshal(schema[keyword], &variants) != nil {
			continue
		}
		for _, variant := range variants {
			schemaText(variant, parts)
		}
	}
}

// tokenize lowercases text, splits it on every run of non-alphanumeric
// characters, and drops the empty terms.
func tokenize(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
}

// uniqueTerms returns the query's distinct terms in sorted order, so the score
// sum has one fixed order.
func uniqueTerms(terms []string) []string {
	seen := make(map[string]bool, len(terms))
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		if seen[term] {
			continue
		}
		seen[term] = true
		out = append(out, term)
	}
	sort.Strings(out)
	return out
}
