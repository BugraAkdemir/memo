package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func editCall(t *testing.T, dir string, args EditFileArgs) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return EditFile(context.Background(), raw, dir, nil)
}

func TestEditFile_CountsTheMatches(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	const original = "func a() {\n\treturn nil\n}\n\nfunc b() {\n\treturn nil\n}\n"
	reset := func() {
		if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	reset()
	if _, err := editCall(t, dir, EditFileArgs{Path: "a.go", OldString: "missing", NewString: "x"}); err == nil {
		t.Error("no match: want an error")
	}

	_, err := editCall(t, dir, EditFileArgs{Path: "a.go", OldString: "return nil", NewString: "return err"})
	if err == nil {
		t.Fatal("two matches: want an error, the first one was changed silently")
	}
	for _, want := range []string{"2 places", "2, 6"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if read() != original {
		t.Error("the file changed although the edit failed")
	}
	raw, _ := json.Marshal(EditFileArgs{Path: "a.go", OldString: "return nil", NewString: "return err"})
	if _, err := EditFilePreview(raw, dir); err == nil {
		t.Error("the preview shows a diff for an edit that will fail")
	}

	out, err := editCall(t, dir, EditFileArgs{Path: "a.go", OldString: "func b() {\n\treturn nil", NewString: "func b() {\n\treturn err"})
	if err != nil || !strings.Contains(out, "lines 5-6") {
		t.Errorf("one match: out=%q err=%v", out, err)
	}
	if want := "func a() {\n\treturn nil\n}\n\nfunc b() {\n\treturn err\n}\n"; read() != want {
		t.Errorf("content = %q", read())
	}

	reset()
	if _, err := editCall(t, dir, EditFileArgs{Path: "a.go", OldString: "return nil", NewString: "return err", ReplaceAll: true}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(read(), "return err"); n != 2 {
		t.Errorf("replace_all changed %d places, want 2", n)
	}
}

func TestPreviews_ShowPathCountsAndDiff(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		preview func(json.RawMessage, string) (string, error)
		args    string
		want    []string
	}{
		{"edit", EditFilePreview, `{"path":"a.txt","old_string":"two","new_string":"2"}`, []string{"a.txt: 1 lines added, 1 lines removed", "\n-two\n+2\n", "\n one\n"}},
		{"insert", InsertLinePreview, `{"path":"a.txt","line_number":2,"content":"new"}`, []string{"1 lines added, 0 lines removed", "\n+new\n"}},
		{"delete lines", DeleteLinesPreview, `{"path":"a.txt","start_line":1,"end_line":2}`, []string{"0 lines added, 2 lines removed", "\n-one\n-two\n"}},
		{"overwrite", WriteFilePreview, `{"path":"a.txt","content":"one\nthree\n"}`, []string{"0 lines added, 1 lines removed", "\n-two\n"}},
		{"new file", WriteFilePreview, `{"path":"b.txt","content":"x\ny\n"}`, []string{"New file", "b.txt: 2 lines added", "\n+x\n+y\n"}},
		{"delete file", DeleteFilePreview, `{"path":"a.txt"}`, []string{"a.txt"}},
	}
	for _, c := range cases {
		got, err := c.preview(json.RawMessage(c.args), dir)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: preview %q lacks %q", c.name, got, want)
			}
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "one\ntwo\nthree\n" {
		t.Errorf("a preview changed the file: %q", data)
	}
	if _, err := WriteFilePreview(json.RawMessage(`{"path":"../x.txt","content":"x"}`), dir); err == nil {
		t.Error("a write outside the project got a preview")
	}
}

func TestChangePreview_SaysWhatIsCut(t *testing.T) {
	var b strings.Builder
	for i := 0; i < previewMaxLines*2; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	got := changePreview("big.txt", "", b.String())
	if !strings.Contains(got, fmt.Sprintf("%d lines added", previewMaxLines*2)) {
		t.Errorf("the real count is missing: %q", got[:80])
	}
	if !strings.Contains(got, "The preview is cut here") {
		t.Error("the preview is cut without saying so")
	}
}

func TestDiffLines_KeepsUnchangedLinesOutOfTheCount(t *testing.T) {
	_, added, removed := diffLines("a\nb\nc\nd\n", "a\nB\nc\nD\ne\n")
	if added != 3 || removed != 2 {
		t.Errorf("added=%d removed=%d, want 3 and 2", added, removed)
	}
	lines, added, removed := diffLines("same\n", "same\n")
	if len(lines) != 0 || added != 0 || removed != 0 {
		t.Errorf("equal texts gave %v +%d -%d", lines, added, removed)
	}
}
