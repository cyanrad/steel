package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestOpenProjectFolderValidatesAndLaunches(t *testing.T) {
	st := openTestStore(t)
	projectDir := t.TempDir()
	proj, err := st.CreateProject(CreateProjectInput{
		Name:   "Demo",
		Folder: projectDir,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	var openedDir string
	prev := openFolderCmdFn
	openFolderCmdFn = func(dir string) *exec.Cmd {
		openedDir = dir
		// Re-run this test binary with no tests selected: a fast no-op that exists on every OS.
		return exec.Command(os.Args[0], "-test.run=^$")
	}
	t.Cleanup(func() { openFolderCmdFn = prev })

	if err := st.OpenProjectFolder(proj.ID); err != nil {
		t.Fatalf("OpenProjectFolder: %v", err)
	}
	if openedDir != proj.Folder {
		t.Fatalf("expected openedDir %q, got %q", proj.Folder, openedDir)
	}

	if err := st.OpenProjectFolder("missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown project, got %v", err)
	}

	// Missing folder on disk should return an error without launching.
	goneDir := filepath.Join(t.TempDir(), "vanished")
	if err := os.MkdirAll(goneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	proj2, err := st.CreateProject(CreateProjectInput{Name: "Gone", Folder: goneDir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(goneDir); err != nil {
		t.Fatal(err)
	}
	if err := st.OpenProjectFolder(proj2.ID); err == nil {
		t.Fatalf("expected error when project folder no longer exists")
	}
}

func TestDeleteProjectCleansUpOwnedAssets(t *testing.T) {
	st := openTestStore(t)
	projectDir := t.TempDir()
	proj, err := st.CreateProject(CreateProjectInput{
		Name:   "Disposable",
		Folder: projectDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	attDir := filepath.Join(st.DataDir(), "chat-attachments", proj.ID)
	if err := os.MkdirAll(attDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := st.DeleteProject(proj.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := os.Stat(attDir); !os.IsNotExist(err) {
		t.Fatalf("expected chat-attachments dir %q to be removed", attDir)
	}
	// User's project directory on disk must remain untouched.
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("user project dir must not be deleted: %v", err)
	}
}
