package replcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestSplitQuoted(tt *testing.T) {
	cases := []struct {
		line   string
		want   []string
		quoted int
	}{
		{` create "Girişi düzelt" "test ekle" son`, []string{"create", "Girişi düzelt", "test ekle", "son"}, 2},
		{`create Ali'nin listesi`, []string{"create", "Ali'nin", "listesi"}, 0},
		{`create “Fix login” “add tests”`, []string{"create", "Fix login", "add tests"}, 2},
		{`create "say \"hi\"" "open`, []string{"create", `say "hi"`, "open"}, 2},
		{"  ", nil, 0},
	}
	for _, c := range cases {
		got, quoted := splitQuoted(c.line)
		if !reflect.DeepEqual(got, c.want) || quoted != c.quoted {
			tt.Errorf("splitQuoted(%s) = %q, %d; want %q, %d", c.line, got, quoted, c.want, c.quoted)
		}
	}
}

// taskListServer knows three lists and records what is created and started.
func taskListServer(tt *testing.T) (srv *httptest.Server, created *map[string]any, started *[]string) {
	tt.Helper()
	created, started = &map[string]any{}, &[]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tasklists", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(created)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "new-list"})
			return
		}
		_ = json.NewEncoder(w).Encode([]TaskListInfo{
			{ID: "aaaa1111-1", Title: "Eski", CreatedAt: "2026-01-01 10:00", UpdatedAt: "2026-12-01 10:00"},
			{ID: "aaaa2222-2", Title: "Yeni", CreatedAt: "2026-06-01 10:00", UpdatedAt: "2026-06-01 10:00"},
			{ID: "b7", Title: "Orta", CreatedAt: "2026-03-01 10:00", UpdatedAt: "2026-03-01 10:00"},
		})
	})
	mux.HandleFunc("/api/tasklists/", func(w http.ResponseWriter, r *http.Request) {
		*started = append(*started, strings.TrimPrefix(r.URL.Path, "/api/tasklists/"))
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})
	srv = httptest.NewServer(mux)
	tt.Cleanup(srv.Close)
	return srv, created, started
}

// Every word became a task of its own, and starting the list ran the agent on
// single words.
func TestTaskListCreate_QuotedTextIsOneTask(tt *testing.T) {
	srv, created, _ := taskListServer(tt)
	s, out := newTestSession(tt, srv)

	s.handleCommand(`/tasklist create "Girişi düzelt" "oturum hatasını bul" "test ekle"`)
	if (*created)["title"] != "Girişi düzelt" || !reflect.DeepEqual((*created)["items"], []any{"oturum hatasını bul", "test ekle"}) {
		tt.Errorf("created %v", *created)
	}

	*created = map[string]any{}
	s.handleCommand("/tasklist create Girişi düzelt test ekle")
	if len(*created) != 0 {
		tt.Errorf("without quotes a list was made of single words: %v", *created)
	}
	if !strings.Contains(out.String(), t("tasklist_create_usage")) {
		tt.Errorf("no word on how to write it:\n%s", out.String())
	}
}

func TestTaskListCreate_AsksLineByLineOnATerminal(tt *testing.T) {
	srv, created, _ := taskListServer(tt)
	s, _ := downloadSession(srv.URL, strings.NewReader(""), "oturum hatasını bul\ntest ekle\n\n")
	s.handleCommand("/tasklist create Girişi düzelt")
	if (*created)["title"] != "Girişi düzelt" || !reflect.DeepEqual((*created)["items"], []any{"oturum hatasını bul", "test ekle"}) {
		tt.Errorf("created %v", *created)
	}
}

func TestTaskList_NumberAndStartOfIDWork(tt *testing.T) {
	srv, _, started := taskListServer(tt)
	s, out := newTestSession(tt, srv)

	s.handleCommand("/tasklist list")
	list := stripANSI(out.String())
	if !strings.Contains(list, "1. Yeni aaaa2222") || !strings.Contains(list, "2. Orta b7") || !strings.Contains(list, "3. Eski aaaa1111") {
		tt.Errorf("list, newest first and numbered:\n%s", list)
	}

	s.handleCommand("/tasklist start 2")
	s.handleCommand("/tasklist start aaaa1")
	s.handleCommand("/tasklist start aaaa2222-2")
	if want := []string{"b7/start", "aaaa1111-1/start", "aaaa2222-2/start"}; !reflect.DeepEqual(*started, want) {
		tt.Errorf("requests %v, want %v", *started, want)
	}

	out.Reset()
	s.handleCommand("/tasklist start aaaa")
	s.handleCommand("/tasklist start zzz")
	if len(*started) != 3 {
		tt.Errorf("an unclear id was sent on: %v", *started)
	}
	if got := out.String(); !strings.Contains(got, "aaaa1111-1") || !strings.Contains(got, "aaaa2222-2") || !strings.Contains(got, "zzz") {
		tt.Errorf("the possible lists are not named:\n%s", got)
	}
}
