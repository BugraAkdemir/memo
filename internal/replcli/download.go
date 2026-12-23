package replcli

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// downloadMenuMax is how many search hits the picker shows. The menu redraws
// in place, so it has to fit on a small terminal.
const downloadMenuMax = 15

// downloadPoll is how often a running download is asked for its progress. A
// variable so tests need not wait for it.
var downloadPoll = time.Second

// cmdModelDownload finds a model on Hugging Face and downloads it: search,
// pick a repository, pick a file, watch the progress. It is how a server
// without the desktop app gets its first model.
//
// An earlier version of this was removed because its progress loop never read
// the keyboard, so a stalled download could not be left. Now Esc leaves the
// wait at any moment and asks whether the download should go on.
func (s *session) cmdModelDownload(args []string) {
	if s.keys == nil { // nobody to pick from a menu: name the commands instead
		fmt.Fprintf(s.out, t("download_guide")+"\n", s.client.baseURL)
		return
	}
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		input, ok := s.promptLine(t("download_search_prompt"))
		query = strings.TrimSpace(input)
		if !ok || query == "" {
			fmt.Fprintln(s.out, dim(t("cancelled_dot")))
			return
		}
	}

	repos, err := s.client.SearchModels(s.ctx, query)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("generic_error"), err))
		return
	}
	if len(repos) == 0 {
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("download_nothing_found"), query)))
		return
	}
	repos = repos[:min(len(repos), downloadMenuMax)]
	items := make([]menuItem, len(repos))
	for i, r := range repos {
		items[i] = menuItem{Label: r.ID, Hint: fmt.Sprintf("⬇ %d", r.Downloads)}
	}
	idx := selectFromMenu(s.out, s.keys, t("menu_title_pick_repo"), items)
	if idx < 0 {
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return
	}
	repo := repos[idx].ID

	files, err := s.client.ListModelFiles(s.ctx, repo)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("generic_error"), err))
		return
	}
	if len(files) == 0 {
		fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("download_no_files"), repo)))
		return
	}
	// The usual choice first: the list is by name and may be cut below.
	slices.SortStableFunc(files, func(a, b GGUFFile) int {
		return cmp.Compare(quantRank(a.Filename), quantRank(b.Filename))
	})
	if hidden := len(files) - downloadMenuMax; hidden > 0 {
		fmt.Fprintln(s.out, dim(fmt.Sprintf(t("download_more_files"), hidden, repo)))
		files = files[:downloadMenuMax]
	}
	items = make([]menuItem, len(files))
	for i, f := range files {
		items[i] = menuItem{Label: f.Filename, Hint: fmt.Sprintf("%.1f GB", float64(f.Size)/1e9)}
	}
	idx = selectFromMenu(s.out, s.keys, t("menu_title_pick_file"), items)
	if idx < 0 {
		fmt.Fprintln(s.out, dim(t("cancelled_dot")))
		return
	}
	file := files[idx]

	if err := s.client.DownloadModel(s.ctx, repo, file.Filename, file.Size); err != nil {
		fmt.Fprintln(s.out, errorf(t("start_failed"), err))
		return
	}
	s.followDownload(repo, file.Filename)
}

// quantRank puts Q4_K_M, the usual balance of size and quality, first.
func quantRank(filename string) int {
	if strings.Contains(strings.ToUpper(filename), "Q4_K_M") {
		return 0
	}
	return 1
}

// followDownload shows a running download until it ends or the person leaves
// the wait with Esc / Ctrl+C.
func (s *session) followDownload(repo, filename string) {
	fmt.Fprintln(s.out, dim(t("download_started")))
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.interruptCancel = cancel
	s.startInterruptWatch()
	sp := newSpinner(s.out)
	sp.SetLabel(dim(filename))
	// Gives the line and the keyboard back before anything is printed or asked.
	release := func() {
		sp.Stop()
		s.stopInterruptWatch()
		s.interruptCancel = nil
	}

	ticker := time.NewTicker(downloadPoll)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			release()
			s.leaveDownload(repo, filename)
			return
		case <-ticker.C:
		}
		progress, err := s.client.DownloadProgress(ctx)
		if err != nil {
			// One lost answer is not the end of a download of several gigabytes.
			if failures++; ctx.Err() == nil && failures >= 5 {
				release()
				fmt.Fprintln(s.out, errorf(t("generic_error"), err))
				return
			}
			continue
		}
		failures = 0
		var current *ModelDownloadProgress
		for i := range progress {
			if progress[i].RepoID == repo && progress[i].Filename == filename {
				current = &progress[i]
			}
		}
		if current == nil { // no longer in the list: it has ended
			release()
			s.offerDownloaded(filename)
			return
		}
		if current.Error != "" {
			release()
			fmt.Fprintln(s.out, errorf(t("download_failed"), current.Error))
			return
		}
		sp.SetLabel(dim(fmt.Sprintf("%s  %.1f%%  %s", filename, current.Percent, current.Speed)))
	}
}

// leaveDownload asks what happens to a download whose wait was left.
func (s *session) leaveDownload(repo, filename string) {
	answer, ok := s.promptLine(bold(t("download_keep_prompt")))
	if ok && answeredNo(answer) {
		if err := s.client.CancelDownload(s.ctx, repo, filename); err != nil {
			fmt.Fprintln(s.out, errorf(t("generic_error"), err))
			return
		}
		fmt.Fprintln(s.out, dim(t("download_cancelled")))
		return
	}
	fmt.Fprintln(s.out, dim(t("download_goes_on")))
}

// offerDownloaded checks that the file really arrived and offers to start it.
func (s *session) offerDownloaded(filename string) {
	models, err := s.client.ListLocalModels(s.ctx)
	if err != nil {
		fmt.Fprintln(s.out, errorf(t("models_list_failed_plain"), err))
		return
	}
	for i := range models {
		if !strings.EqualFold(filepath.Base(models[i].Filename), path.Base(filename)) {
			continue
		}
		fmt.Fprintln(s.out, green(fmt.Sprintf(t("download_done"), models[i].Filename)))
		if answer, ok := s.promptLine(bold(t("download_start_prompt"))); ok && answeredYes(answer) {
			s.startAndReport(&models[i], models[i].IsEmbedding)
		}
		return
	}
	fmt.Fprintln(s.out, yellow(fmt.Sprintf(t("download_not_there"), filename)))
}

func answeredYes(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes", "e", "evet":
		return true
	}
	return false
}

func answeredNo(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "n", "no", "h", "hayır", "hayir":
		return true
	}
	return false
}
