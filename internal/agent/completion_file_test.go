package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"steel/internal/store"
)

func TestCompletionFileCommand(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	project, err := st.CreateProject(store.CreateProjectInput{Name: "Test", Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(project.ID, "Test", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{store: st}
	path := filepath.Join(project.Folder, "Example file.txt")
	if err := os.WriteFile(path, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, err := r.completionFileCommand(chat.ID, path)
	if err != nil || !slices.Equal(cmd.Args, []string{"explorer.exe", "/select,", path}) {
		t.Fatalf("unexpected Explorer command: %v, %v", cmd, err)
	}
	for _, invalid := range []string{project.Folder, filepath.Join(project.Folder, "gone.txt"), "Example file.txt"} {
		if _, err := r.completionFileCommand(chat.ID, invalid); err == nil {
			t.Errorf("accepted invalid file %q", invalid)
		}
	}
	if _, err := st.SetChatWorkDir(chat.ID, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.completionFileCommand(chat.ID, path); err == nil {
		t.Fatal("old file accepted after chat switched worktrees")
	}
}

func TestCompletionFile(t *testing.T) {
	dir := t.TempDir()
	started := time.Now().Add(-time.Minute)
	report := filepath.Join(dir, "Final report.pdf")
	source := filepath.Join(dir, "source.go")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	old := filepath.Join(dir, "old.md")
	for _, path := range []string{report, source, outside, old} {
		if err := os.WriteFile(path, []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := started.Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		reply string
		edits []string
		want  string
	}{
		{"[PDF](Final%20report.pdf) and `" + report + "`", []string{"source.go"}, report},
		{"Done.", []string{"source.go"}, source},
		{"[source](source.go#L15) and `old.md`", nil, source},
		{"`source.go` and `Final report.pdf`", []string{"source.go"}, ""},
		{"Done.", []string{"source.go", "Final report.pdf"}, ""},
		{"`" + outside + "` and `../outside.txt`", nil, ""},
		{"`missing` and `old.md` and `.`", nil, ""},
	} {
		if got := completionFile(dir, started, tc.reply, tc.edits); got != tc.want {
			t.Errorf("reply %q, edits %v: got %q, want %q", tc.reply, tc.edits, got, tc.want)
		}
	}
}
