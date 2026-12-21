package agent

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"steel/internal/store"
)

var completionPath = regexp.MustCompile(`\x60([^\x60\r\n]+)\x60|\]\(<?([^<>\r\n)]+)>?\)`)

// Prefer a single output identified in the reply. Otherwise use the run's
// edit history, never the latest edit in another run or a whole-project scan.
func completionFile(dir string, started time.Time, reply string, edits []string) string {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	var selected string
	consider := func(path string) bool {
		rel := filepath.FromSlash(store.NormalizeFileContextPath(dir, path))
		if !filepath.IsLocal(rel) {
			return true
		}
		info, err := root.Stat(rel)
		if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(started) {
			return true
		}
		abs := filepath.Join(dir, rel)
		if selected != "" && !strings.EqualFold(selected, abs) {
			return false
		}
		selected = abs
		return true
	}
	for _, match := range completionPath.FindAllStringSubmatch(reply, 64) {
		path := match[1]
		if path == "" {
			link, _, _ := strings.Cut(match[2], "#")
			path, err = url.PathUnescape(link)
			if err != nil {
				continue
			}
		}
		if !consider(path) {
			return ""
		}
	}
	if selected == "" {
		for _, path := range edits {
			if !consider(path) {
				return ""
			}
		}
	}
	return selected
}

// RevealCompletionFile selects a regular file in Explorer without executing it.
// Recheck the chat root because its worktree may have changed since completion.
func (r *Runner) RevealCompletionFile(chatID, path string) error {
	cmd, err := r.completionFileCommand(chatID, path)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func (r *Runner) completionFileCommand(chatID, path string) (*exec.Cmd, error) {
	chat, err := store.LookupChatSummary(r.store, chatID)
	if err != nil {
		return nil, err
	}
	dir := chat.WorkDir
	if dir == "" {
		project, err := r.store.GetProject(chat.ProjectID)
		if err != nil {
			return nil, err
		}
		dir = project.Folder
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || !filepath.IsAbs(path) || !filepath.IsLocal(rel) {
		return nil, store.ErrInvalidInput
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return nil, store.ErrNotFound
	}
	return exec.Command("explorer.exe", "/select,", filepath.Join(dir, rel)), nil
}
