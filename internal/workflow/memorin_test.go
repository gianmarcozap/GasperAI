package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMemorinAndLegacyMemoryCommandShareExistingData(t *testing.T) {
	root := fixture(t)
	invoke(t, root, 0, "memory", "save", "inventory/cancel", "Old title", "Existing note")
	fromLegacy := invoke(t, root, 0, "memory", "search", "inventory/cancel")
	fromMemorin := invoke(t, root, 0, "memorin", "search", "inventory/cancel")
	if !bytes.Equal(fromLegacy, fromMemorin) {
		t.Fatalf("Memorin did not read the existing legacy record: %s", fromMemorin)
	}
	invoke(t, root, 0, "memorin", "save", "inventory/cancel", "Current title", "Updated note")
	fromLegacy = invoke(t, root, 0, "memory", "search", "inventory/cancel")
	var result struct {
		Matches []struct {
			Title    string
			Revision int
		}
	}
	if err := json.Unmarshal(fromLegacy, &result); err != nil || len(result.Matches) != 1 ||
		result.Matches[0].Title != "Current title" || result.Matches[0].Revision != 2 {
		t.Fatalf("legacy command did not see the new revision: %s (%v)", fromLegacy, err)
	}
}

func TestMemorinSearchWithoutNotesDoesNotCreateAStore(t *testing.T) {
	root := fixture(t)
	out := invoke(t, root, 0, "memorin", "search", "nothing")
	var result struct {
		Mode    string
		Matches []json.RawMessage
	}
	if err := json.Unmarshal(out, &result); err != nil || result.Mode != "none" || result.Matches == nil || len(result.Matches) != 0 {
		t.Fatalf("unexpected empty store: %s (%v)", out, err)
	}
	invoke(t, root, 1, "memorin", "search", "nothing", "--vector", "missing.json", "--min-score", "0.9")
	write(t, root, "invalid.json", `{"model":"fixture","values":[0,0]}`)
	invoke(t, root, 1, "memorin", "save", "topic", "Title", "Note", "--vector", "invalid.json")
	if _, err := os.Stat(filepath.Join(os.Getenv(stateDirEnv), "memory")); !os.IsNotExist(err) {
		t.Fatalf("read or invalid write created memory directories: %v", err)
	}
}

func TestMemorinSearchKeepsOneCurrentTopicAndIsolatesWorkspaces(t *testing.T) {
	root := fixture(t)
	other := t.TempDir()
	key := "inventory/cancel"
	invoke(t, root, 0, "memorin", "save", key, "Previous rule", "obsolete-marker")
	invoke(t, root, 0, "memorin", "save", key, "Current rule", "Restore inventory once for a duplicate cancellation")
	invoke(t, other, 0, "memorin", "save", key, "Foreign rule", "foreign-marker")
	for _, tt := range []struct {
		q     string
		count int
	}{
		{key, 1}, {"inventory duplicate", 1}, {"obsolete-marker", 0}, {"foreign-marker", 0},
	} {
		out := invoke(t, root, 0, "memorin", "search", tt.q)
		var result struct {
			Matches []struct {
				Topic, Title string
				Revision     int
			}
		}
		if err := json.Unmarshal(out, &result); err != nil || result.Matches == nil || len(result.Matches) != tt.count {
			t.Fatalf("search %q: %s (%v)", tt.q, out, err)
		}
		if tt.count == 1 && (result.Matches[0].Topic != key || result.Matches[0].Title != "Current rule" || result.Matches[0].Revision != 2) {
			t.Fatalf("unexpected revision: %s", out)
		}
	}
}

func TestMemorinSemanticFallbackRejectsOldIncompatibleAndWeakVectors(t *testing.T) {
	root := fixture(t)
	other := t.TempDir()
	write(t, root, "relevant.json", "\xef\xbb\xbf"+`{"model":"fixture-v1","values":[1,0]}`)
	write(t, root, "weak.json", `{"model":"fixture-v1","values":[0,1]}`)
	write(t, root, "other-model.json", `{"model":"fixture-v2","values":[1,0]}`)
	write(t, other, "relevant.json", `{"model":"fixture-v1","values":[1,0]}`)
	invoke(t, root, 0, "memorin", "save", "change/old", "Old rule", "Obsolete", "--vector", "relevant.json")
	invoke(t, root, 0, "memorin", "save", "change/old", "Current rule", "No vector assigned to this revision")
	invoke(t, root, 0, "memorin", "save", "change/relevant", "Relevant rule", "Cancellation deduplication", "--vector", "relevant.json")
	invoke(t, root, 0, "memorin", "save", "change/weak", "Weak rule", "Stylesheets", "--vector", "weak.json")
	invoke(t, root, 0, "memorin", "save", "change/incompatible", "Incompatible rule", "Similar words", "--vector", "other-model.json")
	invoke(t, other, 0, "memorin", "save", "change/foreign", "Foreign rule", "Another project", "--vector", "relevant.json")
	out := invoke(t, root, 0, "memorin", "search", "double delivery", "--vector", "relevant.json", "--min-score", "0.9")
	var result struct {
		Mode    string
		Matches []struct {
			Topic string
			Score float64
		}
	}
	if err := json.Unmarshal(out, &result); err != nil || result.Mode != "semantic" || len(result.Matches) != 1 ||
		result.Matches[0].Topic != "change/relevant" || result.Matches[0].Score != 1 {
		t.Fatalf("unexpected semantic results: %s (%v)", out, err)
	}
	invoke(t, root, 1, "memorin", "search", "double delivery", "--vector", "relevant.json")
	out = invoke(t, root, 0, "memorin", "search", "change/old", "--vector", "relevant.json", "--min-score", "0.9")
	result.Matches = nil
	if err := json.Unmarshal(out, &result); err != nil || result.Mode != "exact" || len(result.Matches) != 1 || result.Matches[0].Topic != "change/old" {
		t.Fatalf("semantic overrode exact recall: %s (%v)", out, err)
	}
	invoke(t, root, 0, "memorin", "search", "change/old", "--vector", "missing.json", "--min-score", "0.9")
}

func TestMemorinRecentReturnsLatestActiveNotesWithoutCreatingStore(t *testing.T) {
	root := fixture(t)
	out := invoke(t, root, 0, "memorin", "recent")
	var empty memorinMatches
	if err := json.Unmarshal(out, &empty); err != nil || empty.Mode != "none" || empty.Matches == nil || len(empty.Matches) != 0 {
		t.Fatalf("unexpected empty recent output: %s (%v)", out, err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv(stateDirEnv), "memory")); !os.IsNotExist(err) {
		t.Fatalf("recent read created memory directory: %v", err)
	}
	invoke(t, root, 1, "memorin", "recent", "extra")

	invoke(t, root, 0, "memorin", "save", "topic/a", "First A", "Original note A")
	invoke(t, root, 0, "memorin", "save", "topic/b", "First B", "Note B")
	invoke(t, root, 0, "memorin", "save", "topic/a", "Updated A", "Latest note A")

	for _, args := range [][]string{{"memorin", "recent"}, {"memory", "latest"}, {"memorin", "last"}} {
		out = invoke(t, root, 0, args...)
		var got memorinMatches
		if err := json.Unmarshal(out, &got); err != nil || got.Mode != "recent" || len(got.Matches) != 2 {
			t.Fatalf("%v: unexpected recent matches: %s (%v)", args, out, err)
		}
		if got.Matches[0].Topic != "topic/a" || got.Matches[0].Revision != 2 || got.Matches[0].Title != "Updated A" ||
			got.Matches[1].Topic != "topic/b" || got.Matches[1].Revision != 1 {
			t.Fatalf("%v: unexpected ordering or revision: %+v", args, got.Matches)
		}
	}
}

func TestMemorinRecentSupportsOptionalLimitBetweenOneAndTwenty(t *testing.T) {
	root := fixture(t)
	for _, args := range [][]string{
		{"memorin", "recent", "--limit", "5"},
		{"memorin", "latest", "--limit", "1"},
		{"memorin", "last", "--limit", "20"},
	} {
		out := invoke(t, root, 0, args...)
		var empty memorinMatches
		if err := json.Unmarshal(out, &empty); err != nil || empty.Mode != "none" || empty.Matches == nil || len(empty.Matches) != 0 {
			t.Fatalf("%v: unexpected empty recent --limit output: %s (%v)", args, out, err)
		}
	}
	for _, bad := range [][]string{
		{"memorin", "recent", "--limit"},
		{"memorin", "recent", "--limit", ""},
		{"memorin", "recent", "--limit", "0"},
		{"memorin", "recent", "--limit", "-1"},
		{"memorin", "recent", "--limit", "21"},
		{"memorin", "recent", "--limit", "abc"},
		{"memorin", "recent", "--limit=2"},
		{"memorin", "recent", "--limit", "2", "extra"},
		{"memorin", "recent", "--other", "2"},
		{"memorin", "latest", "--limit", "0"},
		{"memorin", "last", "--limit", "21"},
	} {
		invoke(t, root, 1, bad...)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv(stateDirEnv), "memory")); !os.IsNotExist(err) {
		t.Fatalf("recent --limit read or invalid flag created memory directory: %v", err)
	}

	for _, tc := range []struct {
		topic, title, note string
	}{
		{"topic/one", "Title 1", "Note 1"},
		{"topic/two", "Title 2", "Note 2"},
		{"topic/three", "Title 3", "Note 3"},
		{"topic/four", "Title 4", "Note 4"},
		{"topic/five", "Title 5", "Note 5"},
	} {
		invoke(t, root, 0, "memorin", "save", tc.topic, tc.title, tc.note)
	}
	wantOrder := []string{"topic/five", "topic/four", "topic/three", "topic/two", "topic/one"}

	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"memorin", "recent"}, 3},
		{[]string{"memorin", "recent", "--limit", "1"}, 1},
		{[]string{"memory", "latest", "--limit", "2"}, 2},
		{[]string{"memorin", "recent", "--limit", "4"}, 4},
		{[]string{"memorin", "last", "--limit", "20"}, 5},
	} {
		out := invoke(t, root, 0, tc.args...)
		var got memorinMatches
		if err := json.Unmarshal(out, &got); err != nil || got.Mode != "recent" || len(got.Matches) != tc.want {
			t.Fatalf("%v: expected %d recent matches, got %s (%v)", tc.args, tc.want, out, err)
		}
		for i := 0; i < tc.want; i++ {
			if got.Matches[i].Topic != wantOrder[i] {
				t.Fatalf("%v: match[%d] topic = %q, want %q", tc.args, i, got.Matches[i].Topic, wantOrder[i])
			}
		}
	}

	for i := 6; i <= 21; i++ {
		invoke(t, root, 0, "memorin", "save", fmt.Sprintf("topic/%02d", i), fmt.Sprintf("Title %d", i), fmt.Sprintf("Note %d", i))
	}
	for _, args := range [][]string{
		{"memorin", "recent", "--limit", "20"},
		{"memorin", "latest", "--limit", "20"},
		{"memorin", "last", "--limit", "20"},
	} {
		out := invoke(t, root, 0, args...)
		var got memorinMatches
		if err := json.Unmarshal(out, &got); err != nil || got.Mode != "recent" || len(got.Matches) != 20 {
			t.Fatalf("%v: expected 20 recent matches, got %s (%v)", args, out, err)
		}
		if got.Matches[0].Topic != "topic/21" || got.Matches[19].Topic != "topic/two" {
			t.Fatalf("%v: unexpected boundary topics: first=%q last=%q", args, got.Matches[0].Topic, got.Matches[19].Topic)
		}
	}
}
