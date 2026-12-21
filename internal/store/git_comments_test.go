package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestGitCommentsLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "steel.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	projDir := t.TempDir()
	proj, err := st.CreateProject(CreateProjectInput{
		Name:   "Demo",
		Folder: projDir,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Create inline range comment with reversed bounds and absolute path -> normalized.
	c1, err := st.CreateGitComment(CreateGitCommentInput{
		ProjectID:   proj.ID,
		WorkDir:     projDir, // matches project root -> stored as ""
		Branch:      "feat/comments",
		FilePath:    filepath.Join(projDir, "internal", "git", "viewer.go"),
		Side:        GitCommentSideNew,
		StartLine:   45,
		EndLine:     40,
		LineContent: "func parse() {\n\treturn\n}",
		Body:        "Extract this parser helper.",
	})
	if err != nil {
		t.Fatalf("CreateGitComment c1: %v", err)
	}
	if c1.WorkDir != "" {
		t.Fatalf("expected root workDir to normalize to empty string, got %q", c1.WorkDir)
	}
	if c1.FilePath != "internal/git/viewer.go" {
		t.Fatalf("expected normalized path internal/git/viewer.go, got %q", c1.FilePath)
	}
	if c1.StartLine != 40 || c1.EndLine != 45 {
		t.Fatalf("expected clamped ascending range 40..45, got %d..%d", c1.StartLine, c1.EndLine)
	}
	if c1.Status != GitCommentOpen {
		t.Fatalf("expected open status, got %q", c1.Status)
	}

	// Create file-level comment on a PR diff (local-only, never pushed).
	c2, err := st.CreateGitComment(CreateGitCommentInput{
		ProjectID: proj.ID,
		Branch:    "feat/pr",
		PRNumber:  42,
		FilePath:  "./frontend/src/GitView.svelte",
		Side:      GitCommentSideFile,
		Body:      "Split this into smaller helpers.",
	})
	if err != nil {
		t.Fatalf("CreateGitComment c2: %v", err)
	}
	if c2.Side != GitCommentSideFile || c2.StartLine != 0 || c2.EndLine != 0 || c2.PRNumber != 42 {
		t.Fatalf("unexpected file-level PR comment: %+v", c2)
	}
	if c2.FilePath != "frontend/src/GitView.svelte" {
		t.Fatalf("unexpected file path: %q", c2.FilePath)
	}

	// Count open comments
	cnt, err := st.CountOpenGitComments(proj.ID)
	if err != nil || cnt != 2 {
		t.Fatalf("CountOpenGitComments = %d, %v; want 2", cnt, err)
	}

	// Update comment body
	updated, err := st.UpdateGitComment(c1.ID, "Extract this parser helper and add unit tests.")
	if err != nil {
		t.Fatalf("UpdateGitComment: %v", err)
	}
	if updated.Body != "Extract this parser helper and add unit tests." {
		t.Fatalf("unexpected updated body: %q", updated.Body)
	}

	// Resolve c1 as agent with resolution note
	resolved, err := st.ResolveGitComment(c1.ID, "Extracted parseDiffHeader and added tests.", "agent")
	if err != nil {
		t.Fatalf("ResolveGitComment: %v", err)
	}
	if resolved.Status != GitCommentResolved || resolved.ResolvedBy != "agent" || resolved.ResolutionNote == "" || resolved.ResolvedAt == "" {
		t.Fatalf("unexpected resolved comment: %+v", resolved)
	}

	// List filters
	openList, err := st.ListGitComments(proj.ID, "open")
	if err != nil || len(openList) != 1 || openList[0].ID != c2.ID {
		t.Fatalf("ListGitComments(open) = %+v, %v", openList, err)
	}
	resList, err := st.ListGitComments(proj.ID, "resolved")
	if err != nil || len(resList) != 1 || resList[0].ID != c1.ID {
		t.Fatalf("ListGitComments(resolved) = %+v, %v", resList, err)
	}
	allList, err := st.ListGitComments(proj.ID, "all")
	if err != nil || len(allList) != 2 || allList[0].Status != GitCommentOpen {
		t.Fatalf("ListGitComments(all) should put open comments first: %+v, %v", allList, err)
	}

	// Reopen c1
	reopened, err := st.ReopenGitComment(c1.ID)
	if err != nil {
		t.Fatalf("ReopenGitComment: %v", err)
	}
	if reopened.Status != GitCommentOpen || reopened.ResolutionNote != "" || reopened.ResolvedBy != "" || reopened.ResolvedAt != "" {
		t.Fatalf("unexpected reopened comment: %+v", reopened)
	}

	// Resolve again & ClearResolvedGitComments
	if _, err := st.ResolveGitComment(c1.ID, "Done", "agent"); err != nil {
		t.Fatalf("re-resolve: %v", err)
	}
	cleared, err := st.ClearResolvedGitComments(proj.ID)
	if err != nil || cleared != 1 {
		t.Fatalf("ClearResolvedGitComments = %d, %v; want 1", cleared, err)
	}
	if _, err := st.GetGitComment(c1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after clearing resolved, got %v", err)
	}

	// Delete remaining comment
	if err := st.DeleteGitComment(c2.ID); err != nil {
		t.Fatalf("DeleteGitComment: %v", err)
	}
	if err := st.DeleteGitComment(c2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting twice, got %v", err)
	}
}
