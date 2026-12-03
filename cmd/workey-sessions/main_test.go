package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseBool(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  bool
		ok    bool
	}{
		{"true", true, true},
		{"false", false, true},
		{" TRUE ", true, true},
		{"1", false, false},
		{"", false, false},
	} {
		got, err := parseBool(tc.input)
		if (err == nil) != tc.ok || (err == nil && got != tc.want) {
			t.Errorf("parseBool(%q) = %v, %v; want %v, ok=%v", tc.input, got, err, tc.want, tc.ok)
		}
	}
}

func TestImportRejectsEmptyBeforeOpeningStore(t *testing.T) {
	file := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opened := false
	err := run(t.Context(), []string{"import", "--file", file},
		func(string) string { return "configured" }, nil, nil,
		func(string, string) (store, error) {
			opened = true
			return nil, nil
		})
	if err == nil {
		t.Fatal("expected empty input to be rejected")
	}
	if opened {
		t.Fatal("opened the database for empty input")
	}
}
