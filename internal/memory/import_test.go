// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestImport_WithoutAnEmbeddingModel: imported rows used to be missing from
// the keyword index until a restart, and rows that were there already were
// counted as imported.
func TestImport_WithoutAnEmbeddingModel(t *testing.T) {
	ctx := context.Background()
	src := newRecallStore(t, bagOfWordsEmbedding(32), 32)
	if err := src.SaveExplicit(ctx, AllProjects, "User's cello is from 1952", ""); err != nil {
		t.Fatal(err)
	}
	if err := src.SaveInteraction(ctx, AllProjects, "the telescope has a silver mirror", "noted"); err != nil {
		t.Fatal(err)
	}
	data, err := src.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}

	dst := newRecallStore(t, func(context.Context, string) ([]float32, error) {
		return nil, errors.New("connection refused")
	}, 32)
	res, err := dst.Import(ctx, data)
	if err != nil || res != (ImportResult{Added: 2}) {
		t.Fatalf("Import = %+v, %v", res, err)
	}
	if dst.useFTS {
		got, err := dst.RetrieveLexicalContext(ctx, AllProjects, "telescope", 5)
		if err != nil || len(got) != 1 {
			t.Fatalf("keyword search after the import: %+v, %v", got, err)
		}
	}
	if res, err = dst.Import(ctx, data); err != nil || res != (ImportResult{Skipped: 2}) {
		t.Fatalf("second Import = %+v, %v", res, err)
	}

	// A deleted memory comes back from the file.
	facts, err := dst.GetPinnedFacts(ctx, AllProjects)
	if err != nil || len(facts) != 1 {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
	if _, err := dst.DeleteByUUIDs(ctx, []string{facts[0].ID}); err != nil {
		t.Fatal(err)
	}
	if res, err = dst.Import(ctx, data); err != nil || res != (ImportResult{Added: 1, Skipped: 1}) {
		t.Fatalf("Import after a delete = %+v, %v", res, err)
	}
}

func TestImport_RefusesOtherFiles(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, bagOfWordsEmbedding(16), 16)
	for _, data := range []string{"", "not json", `{"facts": ["x"]}`, `[1, 2]`} {
		if _, err := s.Import(ctx, []byte(data)); !errors.Is(err, ErrNotAnExport) {
			t.Errorf("Import(%q) = %v", data, err)
		}
	}
	data, _ := json.Marshal(ExportPayload{Version: 2, Memories: []ExportMemory{
		{Content: "no id, no time", Tags: "rule", Source: "explicit", Importance: 5, UserEdited: true},
		{UUID: "empty", Content: "  "},
	}})
	res, err := s.Import(ctx, data)
	if err != nil || res != (ImportResult{Added: 1, Failed: 1}) {
		t.Fatalf("Import = %+v, %v", res, err)
	}
	facts, err := s.GetPinnedFacts(ctx, AllProjects)
	if err != nil || len(facts) != 1 || facts[0].Timestamp == "" || facts[0].ID == "" {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
	back, err := s.Export(ctx)
	if err != nil || !strings.Contains(string(back), `"user_edited":true`) {
		t.Fatalf("the person's edit is not kept: %s, %v", back, err)
	}
}

// TestForgetHistory leaves the facts and can be undone.
func TestForgetHistory(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, bagOfWordsEmbedding(32), 32)
	if err := s.SaveExplicit(ctx, AllProjects, "User plays the cello", ""); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"bread needs yeast", "the telescope is broken"} {
		if err := s.SaveInteraction(ctx, AllProjects, m, "ok"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.ForgetHistory(ctx); err != nil || n != 2 || s.Count() != 1 {
		t.Fatalf("ForgetHistory = %d, %v, count %d", n, err, s.Count())
	}
	if n, err := s.UndoLastDelete(ctx); err != nil || n != 2 || s.Count() != 3 {
		t.Fatalf("UndoLastDelete = %d, %v, count %d", n, err, s.Count())
	}
}
