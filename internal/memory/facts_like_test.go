// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"testing"
)

func TestFindFactsLike(t *testing.T) {
	ctx := context.Background()
	s := newRecallStore(t, bagOfWordsEmbedding(256), 256)
	for _, f := range []string{"Ali'nin doğum günü 5 Mayıs", "Ali tenis oynuyor", "Köpeğimin adı Zeytin", "User's address is 12 Rose Street"} {
		if err := s.SaveExplicit(ctx, AllProjects, f, ""); err != nil {
			t.Fatal(err)
		}
	}
	for text, want := range map[string][]string{
		"Ali'nin doğum gününü": {"Ali'nin doğum günü 5 Mayıs"}, // the closest only
		"köpeğim":              {"Köpeğimin adı Zeytin"},
		"my old address":       {"User's address is 12 Rose Street"},
		"my bank account":      nil,
	} {
		got, err := s.FindFactsLike(ctx, AllProjects, text, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Errorf("FindFactsLike(%q) = %+v, want %v", text, got, want)
			continue
		}
		for i := range want {
			if got[i].Content != want[i] {
				t.Errorf("FindFactsLike(%q)[%d] = %q, want %q", text, i, got[i].Content, want[i])
			}
		}
	}
	if got, err := s.FindFactsLike(ctx, AllProjects, "Ali", 1); err != nil || len(got) != 1 {
		t.Errorf("the limit is not kept: %+v, %v", got, err)
	}
}
