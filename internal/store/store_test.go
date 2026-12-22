package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	// Include a space in the path to verify URI DSN escaping on Windows.
	dbPath := filepath.Join(t.TempDir(), "steel data", "steel.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.ServiceShutdown(); err != nil {
			t.Errorf("ServiceShutdown: %v", err)
		}
	})
	return st
}

func makeDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	return dir
}

func TestProjectCRUDAndValidation(t *testing.T) {
	st := openTestStore(t)
	dirA := makeDir(t, "alpha")
	dirB := makeDir(t, "beta")

	// Reject empty name, missing folder, and file path instead of directory.
	if _, err := st.CreateProject(CreateProjectInput{Name: "  ", Folder: dirA}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for blank name, got %v", err)
	}
	if _, err := st.CreateProject(CreateProjectInput{Name: "Alpha", Folder: filepath.Join(dirA, "does-not-exist")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for nonexistent folder, got %v", err)
	}
	filePath := filepath.Join(dirA, "readme.txt")
	if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(CreateProjectInput{Name: "Alpha", Folder: filePath}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for file path, got %v", err)
	}

	p, err := st.CreateProject(CreateProjectInput{
		Name:          "Alpha",
		Folder:        dirA,
		Description:   "Core harness",
		Documentation: "docs/arch.md",
		Context:       "Go + Wails",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Duplicate folder (case-insensitive) must be rejected.
	if _, err := st.CreateProject(CreateProjectInput{Name: "Alpha 2", Folder: strings.ToUpper(dirA)}); !errors.Is(err, ErrDuplicateFolder) {
		t.Fatalf("expected ErrDuplicateFolder, got %v", err)
	}

	updated, err := st.UpdateProject(p.ID, UpdateProjectInput{
		Name:          "Alpha Renamed",
		Folder:        dirB,
		Description:   "Updated desc",
		Documentation: "docs/v2.md",
		Context:       "Updated ctx",
	})
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if updated.Name != "Alpha Renamed" || updated.Folder != dirB || updated.Context != "Updated ctx" {
		t.Fatalf("unexpected updated project: %+v", updated)
	}

	list, err := st.ListProjects()
	if err != nil || len(list) != 1 || list[0].ID != p.ID {
		t.Fatalf("ListProjects: list=%+v err=%v", list, err)
	}

	if err := st.DeleteProject(p.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if _, err := st.GetProject(p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestFlatTicketsAndSubtasks(t *testing.T) {
	st := openTestStore(t)
	p1, err := st.CreateProject(CreateProjectInput{Name: "P1", Folder: makeDir(t, "p1")})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.CreateProject(CreateProjectInput{Name: "P2", Folder: makeDir(t, "p2")})
	if err != nil {
		t.Fatal(err)
	}

	// Reject invalid status, importance, urgency, or missing title.
	if _, err := st.CreateTicket(CreateTicketInput{ProjectID: p1.ID, Title: "", Status: StatusTodo, Importance: ImportanceValuable, Urgency: UrgencyLater}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for blank title, got %v", err)
	}
	if _, err := st.CreateTicket(CreateTicketInput{ProjectID: p1.ID, Title: "T", Status: "invalid", Importance: ImportanceValuable, Urgency: UrgencyLater}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad status, got %v", err)
	}
	if _, err := st.CreateTicket(CreateTicketInput{ProjectID: p1.ID, Title: "T", Status: StatusTodo, Importance: "bad", Urgency: UrgencyLater}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad importance, got %v", err)
	}
	if _, err := st.CreateTicket(CreateTicketInput{ProjectID: p1.ID, Title: "T", Status: StatusTodo, Importance: ImportanceValuable, Urgency: "urgent"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad urgency, got %v", err)
	}

	parent, err := st.CreateTicket(CreateTicketInput{
		ProjectID:     p1.ID,
		Title:         "Build SQLite store",
		Status:        StatusInProgress,
		Importance:    ImportanceCrucial,
		Urgency:       UrgencyASAP,
		Description:   "Add persistence",
		Documentation: "schema.md",
		Context:       "WAL mode",
	})
	if err != nil {
		t.Fatalf("CreateTicket parent: %v", err)
	}
	if parent.Importance != ImportanceCrucial || parent.Urgency != UrgencyASAP {
		t.Fatalf("unexpected fields on parent: %+v", parent)
	}

	other, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  p1.ID,
		Title:      "Cancelled task",
		Status:     StatusCancelled,
		Importance: ImportanceImportant,
		Urgency:    UrgencyThisWeek,
	})
	if err != nil {
		t.Fatalf("CreateTicket other: %v", err)
	}

	sub, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  p1.ID,
		ParentID:   &parent.ID,
		Title:      "Write migration SQL",
		Status:     StatusTodo,
		Importance: ImportanceValuable,
		Urgency:    UrgencyToday,
	})
	if err != nil {
		t.Fatalf("CreateTicket subtask: %v", err)
	}

	// Subtasks cannot have subtasks of their own.
	if _, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  p1.ID,
		ParentID:   &sub.ID,
		Title:      "Nested subtask",
		Status:     StatusTodo,
		Importance: ImportanceValuable,
		Urgency:    UrgencyLater,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for nested subtask, got %v", err)
	}
	if _, err := st.ListSubtasks(sub.ID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for ListSubtasks on subtask, got %v", err)
	}

	// Cross-project parent must be rejected.
	if _, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  p2.ID,
		ParentID:   &parent.ID,
		Title:      "Cross project child",
		Status:     StatusTodo,
		Importance: ImportanceValuable,
		Urgency:    UrgencyLater,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cross-project parent, got %v", err)
	}

	// A ticket that owns subtasks cannot be demoted into a subtask.
	if _, err := st.UpdateTicket(parent.ID, UpdateTicketInput{
		ParentID:   &other.ID,
		Title:      parent.Title,
		Status:     parent.Status,
		Importance: parent.Importance,
		Urgency:    parent.Urgency,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput demoting ticket with subtasks, got %v", err)
	}

	// Top-level project tickets exclude subtasks; ListSubtasks returns children.
	topLevel, err := st.ListProjectTickets(p1.ID)
	if err != nil || len(topLevel) != 2 {
		t.Fatalf("ListProjectTickets: %+v err=%v", topLevel, err)
	}
	subs, err := st.ListSubtasks(parent.ID)
	if err != nil || len(subs) != 1 || subs[0].ID != sub.ID {
		t.Fatalf("ListSubtasks: %+v err=%v", subs, err)
	}
}

func TestPromptHistoryIsolationAndSubtaskRestrictions(t *testing.T) {
	st := openTestStore(t)
	proj, err := st.CreateProject(CreateProjectInput{Name: "Steel", Folder: makeDir(t, "steel")})
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  proj.ID,
		Title:      "Main ticket",
		Status:     StatusTodo,
		Importance: ImportanceImportant,
		Urgency:    UrgencyToday,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherTicket, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  proj.ID,
		Title:      "Sibling ticket",
		Status:     StatusTodo,
		Importance: ImportanceValuable,
		Urgency:    UrgencyLater,
	})
	if err != nil {
		t.Fatal(err)
	}
	subtask, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  proj.ID,
		ParentID:   &ticket.ID,
		Title:      "Subtask",
		Status:     StatusTodo,
		Importance: ImportanceValuable,
		Urgency:    UrgencyLater,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Subtasks cannot have direct prompts or prompt history.
	if _, err := st.RecordTicketPrompt(subtask.ID, "subtask prompt", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for subtask prompt, got %v", err)
	}
	if _, err := st.ListTicketPrompts(subtask.ID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for subtask prompt history, got %v", err)
	}

	// Prompts used on a top-level ticket must NOT leak into the project's prompt history.
	if _, err := st.RecordTicketPrompt(ticket.ID, "ticket prompt", "ticket reply"); err != nil {
		t.Fatal(err)
	}
	projPrompts, err := st.ListProjectPrompts(proj.ID)
	if err != nil || len(projPrompts) != 0 {
		t.Fatalf("expected 0 project prompts before direct project prompt, got %+v err=%v", projPrompts, err)
	}
	ticketPrompts, err := st.ListTicketPrompts(ticket.ID)
	if err != nil || len(ticketPrompts) != 1 || ticketPrompts[0].Prompt != "ticket prompt" {
		t.Fatalf("expected 1 ticket prompt, got %+v err=%v", ticketPrompts, err)
	}

	// A ticket with prompt history cannot be demoted into a subtask.
	if err := st.DeleteTicket(subtask.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTicket(ticket.ID, UpdateTicketInput{
		ParentID:   &otherTicket.ID,
		Title:      ticket.Title,
		Status:     ticket.Status,
		Importance: ticket.Importance,
		Urgency:    ticket.Urgency,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput demoting ticket with prompt history, got %v", err)
	}

	// Recording a direct project prompt appears only on the project.
	if _, err := st.RecordProjectPrompt(proj.ID, "project prompt", "project reply"); err != nil {
		t.Fatal(err)
	}
	projPrompts, err = st.ListProjectPrompts(proj.ID)
	if err != nil || len(projPrompts) != 1 || projPrompts[0].Prompt != "project prompt" {
		t.Fatalf("expected 1 direct project prompt, got %+v err=%v", projPrompts, err)
	}

	// Reject empty prompt text.
	if _, err := st.RecordProjectPrompt(proj.ID, "   ", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for blank prompt, got %v", err)
	}

	// Deleting ticket cascades its prompt while project prompt remains intact.
	if err := st.DeleteTicket(ticket.ID); err != nil {
		t.Fatalf("DeleteTicket: %v", err)
	}
	projPrompts, err = st.ListProjectPrompts(proj.ID)
	if err != nil || len(projPrompts) != 1 {
		t.Fatalf("project prompt should survive ticket delete, got %+v err=%v", projPrompts, err)
	}

	// Deleting project cascades remaining project prompts.
	if err := st.DeleteProject(proj.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	var remaining int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM prompts`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 orphan prompts after project delete, got %d", remaining)
	}
}

func TestLegacyTicketsMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	dir := makeDir(t, "legacy-proj")

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE projects (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, folder TEXT NOT NULL UNIQUE COLLATE NOCASE,
			description TEXT NOT NULL DEFAULT '', documentation TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		CREATE TABLE tickets (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			parent_id TEXT REFERENCES tickets(id) ON DELETE CASCADE, title TEXT NOT NULL,
			status TEXT NOT NULL CHECK (status IN ('todo', 'in_progress', 'blocked', 'done')),
			urgency TEXT NOT NULL CHECK (urgency IN ('low', 'medium', 'high', 'critical')),
			description TEXT NOT NULL DEFAULT '', documentation TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		INSERT INTO projects VALUES ('p1', 'Legacy', ?, '', '', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO tickets VALUES ('t1', 'p1', NULL, 'Old task', 'todo', 'critical', '', '', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	`, dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated DB: %v", err)
	}
	defer st.ServiceShutdown()

	tk, err := st.GetTicket("t1")
	if err != nil {
		t.Fatalf("GetTicket after migration: %v", err)
	}
	if tk.Importance != ImportanceValuable || tk.Urgency != UrgencyASAP {
		t.Fatalf("unexpected migrated ticket: %+v", tk)
	}
	// Verify new status ('cancelled') works after migration.
	updated, err := st.UpdateTicket("t1", UpdateTicketInput{
		Title:      tk.Title,
		Status:     StatusCancelled,
		Importance: ImportanceCrucial,
		Urgency:    UrgencyToday,
	})
	if err != nil || updated.Status != StatusCancelled || updated.Importance != ImportanceCrucial || updated.ClosedAt == "" {
		t.Fatalf("UpdateTicket after migration: %+v err=%v", updated, err)
	}
}

func TestOpenDropsRemovedFeatureData(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "steel.db")
	dir := makeDir(t, "kb-proj")
	assetDir := filepath.Join(dataDir, "knowledge", "p1", "assets")
	if err := os.MkdirAll(assetDir, 0o755); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE projects (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, folder TEXT NOT NULL UNIQUE COLLATE NOCASE,
			status TEXT NOT NULL DEFAULT 'indefinite',
			description TEXT NOT NULL DEFAULT '', documentation TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		CREATE TABLE project_pages (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, slug TEXT NOT NULL);
		CREATE TABLE project_page_revisions (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE);
		CREATE TABLE project_diagrams (project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE, revision INTEGER NOT NULL, graph TEXT NOT NULL);
		CREATE TABLE diagram_changes (seq INTEGER PRIMARY KEY AUTOINCREMENT, project_id TEXT NOT NULL REFERENCES project_diagrams(project_id) ON DELETE CASCADE);
		INSERT INTO projects VALUES ('p1', 'Legacy', ?, 'done', 'desc', '', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO project_pages VALUES ('pg1', 'p1', 'legacy');
		INSERT INTO project_page_revisions VALUES ('r1', 'p1');
		INSERT INTO project_diagrams VALUES ('p1', 1, '{}');
		INSERT INTO diagram_changes (project_id) VALUES ('p1');
	`, dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy DB: %v", err)
	}
	defer st.ServiceShutdown()

	for _, table := range []string{"project_pages", "project_page_revisions", "project_diagrams", "diagram_changes"} {
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("expected table %s to be dropped, count=%d err=%v", table, n, err)
		}
	}
	var statusCols int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('projects') WHERE name = 'status'`).Scan(&statusCols); err != nil || statusCols != 0 {
		t.Fatalf("expected projects.status to be dropped, count=%d err=%v", statusCols, err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "knowledge")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy knowledge dir to be removed, err=%v", err)
	}
	p, err := st.GetProject("p1")
	if err != nil || p.Name != "Legacy" || p.Description != "desc" {
		t.Fatalf("project should survive migration: %+v err=%v", p, err)
	}
	if _, err := st.RenameProject("p1", "Renamed"); err != nil {
		t.Fatalf("RenameProject after migration: %v", err)
	}
}

func TestTicketClosedAtLifecycleAndMigration(t *testing.T) {
	st := openTestStore(t)
	proj, err := st.CreateProject(CreateProjectInput{Name: "Sort", Folder: makeDir(t, "sort-proj")})
	if err != nil {
		t.Fatal(err)
	}

	tk, err := st.CreateTicket(CreateTicketInput{
		ProjectID:  proj.ID,
		Title:      "Ship sorting",
		Status:     StatusTodo,
		Importance: ImportanceCrucial,
		Urgency:    UrgencyToday,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tk.ClosedAt != "" {
		t.Fatalf("expected empty ClosedAt on open ticket, got %q", tk.ClosedAt)
	}

	// Moving to done stamps ClosedAt.
	doneTk, err := st.UpdateTicket(tk.ID, UpdateTicketInput{
		Title:      tk.Title,
		Status:     StatusDone,
		Importance: tk.Importance,
		Urgency:    tk.Urgency,
	})
	if err != nil {
		t.Fatal(err)
	}
	if doneTk.ClosedAt == "" {
		t.Fatalf("expected ClosedAt when moved to done")
	}

	// Editing a done ticket without changing status preserves ClosedAt.
	editedDone, err := st.UpdateTicket(tk.ID, UpdateTicketInput{
		Title:       "Ship sorting (edited)",
		Status:      StatusDone,
		Importance:  tk.Importance,
		Urgency:     tk.Urgency,
		Description: "added notes",
	})
	if err != nil {
		t.Fatal(err)
	}
	if editedDone.ClosedAt != doneTk.ClosedAt {
		t.Fatalf("expected ClosedAt to be preserved on done edit: got %q want %q", editedDone.ClosedAt, doneTk.ClosedAt)
	}

	// Reopening clears ClosedAt.
	reopened, err := st.UpdateTicket(tk.ID, UpdateTicketInput{
		Title:      editedDone.Title,
		Status:     StatusInProgress,
		Importance: tk.Importance,
		Urgency:    tk.Urgency,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ClosedAt != "" {
		t.Fatalf("expected ClosedAt cleared on reopen, got %q", reopened.ClosedAt)
	}

	// Verify v2 database migration adds closed_at and backfills done/cancelled tickets from updated_at.
	dbPath := filepath.Join(t.TempDir(), "v2.db")
	dir := makeDir(t, "v2-proj")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE projects (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, folder TEXT NOT NULL UNIQUE COLLATE NOCASE,
			description TEXT NOT NULL DEFAULT '', documentation TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		CREATE TABLE tickets (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			parent_id TEXT REFERENCES tickets(id) ON DELETE CASCADE, title TEXT NOT NULL,
			status TEXT NOT NULL CHECK (status IN ('todo', 'blocked', 'in_progress', 'cancelled', 'done')),
			importance TEXT NOT NULL CHECK (importance IN ('valuable', 'important', 'crucial')),
			urgency TEXT NOT NULL CHECK (urgency IN ('later', 'this_week', 'today', 'asap')),
			description TEXT NOT NULL DEFAULT '', documentation TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		INSERT INTO projects VALUES ('p1', 'V2', ?, '', '', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO tickets VALUES ('t-done', 'p1', NULL, 'Done task', 'done', 'important', 'today', '', '', '', '2026-01-01T00:00:00Z', '2026-01-05T10:00:00Z');
		INSERT INTO tickets VALUES ('t-todo', 'p1', NULL, 'Todo task', 'todo', 'important', 'today', '', '', '', '2026-01-01T00:00:00Z', '2026-01-05T10:00:00Z');
	`, dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	migrated, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v2 DB: %v", err)
	}
	defer migrated.ServiceShutdown()

	gotDone, err := migrated.GetTicket("t-done")
	if err != nil {
		t.Fatal(err)
	}
	if gotDone.ClosedAt != "2026-01-05T10:00:00Z" {
		t.Fatalf("expected backfilled ClosedAt, got %q", gotDone.ClosedAt)
	}
	gotTodo, err := migrated.GetTicket("t-todo")
	if err != nil {
		t.Fatal(err)
	}
	if gotTodo.ClosedAt != "" {
		t.Fatalf("expected empty ClosedAt on todo row, got %q", gotTodo.ClosedAt)
	}
}
