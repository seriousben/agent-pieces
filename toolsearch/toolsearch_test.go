package toolsearch

import (
	"encoding/json"
	"testing"
)

func TestRank(t *testing.T) {
	docs := []Document{{
		Name:        "web_search",
		Description: "Search the web and return pages.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
	}}
	matches := Rank("search the web", docs, DefaultLimit)
	if len(matches) != 1 || matches[0].Name != "web_search" {
		t.Fatalf("got %v", matches)
	}
}

func TestRankNoMatch(t *testing.T) {
	if got := Rank("nothing here", []Document{{Name: "read"}}, DefaultLimit); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}
