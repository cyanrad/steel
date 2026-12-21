package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const ticketsTableDDL = `
CREATE TABLE IF NOT EXISTS tickets (
	id            TEXT PRIMARY KEY,
	project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	parent_id     TEXT REFERENCES tickets(id) ON DELETE CASCADE,
	title         TEXT NOT NULL,
	status        TEXT NOT NULL CHECK (status IN ('todo', 'blocked', 'in_progress', 'cancelled', 'done')),
	importance    TEXT NOT NULL CHECK (importance IN ('valuable', 'important', 'crucial')),
	urgency       TEXT NOT NULL CHECK (urgency IN ('later', 'this_week', 'today', 'asap')),
	description   TEXT NOT NULL DEFAULT '',
	images_json   TEXT NOT NULL DEFAULT '[]',
	documentation TEXT NOT NULL DEFAULT '',
	context       TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL,
	updated_at    TEXT NOT NULL,
	closed_at     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_tickets_project ON tickets(project_id, parent_id, created_at);
CREATE INDEX IF NOT EXISTS idx_tickets_parent  ON tickets(parent_id, created_at);
`

// Ticket approvals use ticket_id/ticket_title/target_status; tool approvals use tool/reason.
const pendingApprovalsTableDDL = `
CREATE TABLE IF NOT EXISTS pending_approvals (
	id            TEXT PRIMARY KEY,
	chat_id       TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	message_id    TEXT NOT NULL DEFAULT '',
	action        TEXT NOT NULL CHECK (action IN ('move', 'delete', 'tool')),
	ticket_id     TEXT NOT NULL DEFAULT '',
	ticket_title  TEXT NOT NULL DEFAULT '',
	target_status TEXT NOT NULL DEFAULT '',
	tool          TEXT NOT NULL DEFAULT '',
	reason        TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_pending_approvals_chat ON pending_approvals(chat_id, created_at);
`

const schema = `
CREATE TABLE IF NOT EXISTS projects (
	id            TEXT PRIMARY KEY,
	name          TEXT NOT NULL,
	folder        TEXT NOT NULL UNIQUE COLLATE NOCASE,
	status        TEXT NOT NULL DEFAULT 'indefinite',
	description   TEXT NOT NULL DEFAULT '',
	documentation TEXT NOT NULL DEFAULT '',
	context       TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL,
	updated_at    TEXT NOT NULL
);
` + ticketsTableDDL + `
CREATE TABLE IF NOT EXISTS prompts (
	id         TEXT PRIMARY KEY,
	project_id TEXT REFERENCES projects(id) ON DELETE CASCADE,
	ticket_id  TEXT REFERENCES tickets(id) ON DELETE CASCADE,
	prompt     TEXT NOT NULL,
	response   TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	-- Enforces strict isolation: each prompt belongs to exactly one project OR one top-level ticket.
	CHECK ((project_id IS NOT NULL) != (ticket_id IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_prompts_project ON prompts(project_id, created_at);
CREATE INDEX IF NOT EXISTS idx_prompts_ticket  ON prompts(ticket_id, created_at);

CREATE TABLE IF NOT EXISTS chats (
	id              TEXT PRIMARY KEY,
	project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	conversation_id TEXT NOT NULL DEFAULT '',
	title           TEXT NOT NULL,
	provider_id     TEXT NOT NULL DEFAULT 'gemini',
	model_id        TEXT NOT NULL DEFAULT 'neon',
	effort          TEXT NOT NULL DEFAULT 'high',
	pinned          INTEGER NOT NULL DEFAULT 0,
	title_locked    INTEGER NOT NULL DEFAULT 0,
	created_at      TEXT NOT NULL,
	updated_at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_chats_project_updated ON chats(project_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS chat_messages (
	id               TEXT PRIMARY KEY,
	chat_id          TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	role             TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
	text             TEXT NOT NULL DEFAULT '',
	thinking         TEXT NOT NULL DEFAULT '',
	tools_json       TEXT NOT NULL DEFAULT '[]',
	parts_json       TEXT NOT NULL DEFAULT '[]',
	provider_id      TEXT NOT NULL DEFAULT '',
	model_name       TEXT NOT NULL DEFAULT '',
	effort           TEXT NOT NULL DEFAULT '',
	duration_seconds REAL NOT NULL DEFAULT 0,
	error            TEXT NOT NULL DEFAULT '',
	created_at       TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_chat_messages_chat ON chat_messages(chat_id, created_at);

CREATE TABLE IF NOT EXISTS claude_message_points (
	message_id   TEXT PRIMARY KEY REFERENCES chat_messages(id) ON DELETE CASCADE,
	session_id   TEXT NOT NULL,
	message_uuid TEXT NOT NULL,
	work_dir     TEXT NOT NULL,
	copied       INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS app_settings (
	key        TEXT PRIMARY KEY,
	value_json TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

` + pendingApprovalsTableDDL + `

CREATE TABLE IF NOT EXISTS chat_tickets (
	chat_id    TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	ticket_id  TEXT NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	PRIMARY KEY (chat_id, ticket_id)
);

CREATE INDEX IF NOT EXISTS idx_chat_tickets_chat ON chat_tickets(chat_id, created_at);

CREATE TABLE IF NOT EXISTS chat_provider_sessions (
	chat_id         TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	provider_id     TEXT NOT NULL,
	conversation_id TEXT NOT NULL DEFAULT '',
	last_message_id TEXT NOT NULL DEFAULT '',
	updated_at      TEXT NOT NULL,
	PRIMARY KEY (chat_id, provider_id)
);

CREATE TABLE IF NOT EXISTS chat_queued_messages (
	id               TEXT PRIMARY KEY,
	chat_id          TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	position         INTEGER NOT NULL,
	text             TEXT NOT NULL,
	ticket_ids_json  TEXT NOT NULL DEFAULT '[]',
	attachments_json TEXT NOT NULL DEFAULT '[]',
	provider_id      TEXT NOT NULL DEFAULT '',
	model_id         TEXT NOT NULL DEFAULT '',
	model_name       TEXT NOT NULL DEFAULT '',
	effort           TEXT NOT NULL DEFAULT '',
	created_at       TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_chat_queued_messages_chat ON chat_queued_messages(chat_id, position ASC);

CREATE TABLE IF NOT EXISTS project_pages (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	slug       TEXT NOT NULL,
	title      TEXT NOT NULL,
	content    TEXT NOT NULL DEFAULT '',
	is_index   INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(project_id, slug)
);

CREATE INDEX IF NOT EXISTS idx_project_pages_project ON project_pages(project_id, is_index DESC, title COLLATE NOCASE ASC);

CREATE TABLE IF NOT EXISTS project_diagrams (
	project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
	revision   INTEGER NOT NULL,
	graph      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS diagram_changes (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id TEXT NOT NULL REFERENCES project_diagrams(project_id) ON DELETE CASCADE,
	run_id     TEXT NOT NULL,
	work_dir   TEXT NOT NULL,
	path       TEXT NOT NULL COLLATE NOCASE,
	UNIQUE(project_id, run_id, path)
);

CREATE TABLE IF NOT EXISTS project_page_revisions (
	id             TEXT PRIMARY KEY,
	project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	page_id        TEXT NOT NULL,
	page_title     TEXT NOT NULL,
	action         TEXT NOT NULL CHECK (action IN ('created', 'updated', 'deleted', 'restored')),
	author         TEXT NOT NULL DEFAULT 'user',
	before_title   TEXT NOT NULL DEFAULT '',
	after_title    TEXT NOT NULL DEFAULT '',
	before_content TEXT NOT NULL DEFAULT '',
	after_content  TEXT NOT NULL DEFAULT '',
	lines_added    INTEGER NOT NULL DEFAULT 0,
	lines_removed  INTEGER NOT NULL DEFAULT 0,
	created_at     TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_page_revisions_project ON project_page_revisions(project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_page_revisions_page    ON project_page_revisions(page_id, created_at DESC);

CREATE TABLE IF NOT EXISTS file_contexts (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	file_path  TEXT NOT NULL,
	chat_id    TEXT NOT NULL DEFAULT '',
	decision   TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_file_contexts_lookup ON file_contexts(project_id, file_path COLLATE NOCASE, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_file_contexts_chat   ON file_contexts(project_id, chat_id, created_at DESC);

CREATE TABLE IF NOT EXISTS git_comments (
	id              TEXT PRIMARY KEY,
	project_id      TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	work_dir        TEXT NOT NULL DEFAULT '',
	branch          TEXT NOT NULL DEFAULT '',
	pr_number       INTEGER NOT NULL DEFAULT 0,
	file_path       TEXT NOT NULL,
	side            TEXT NOT NULL DEFAULT 'new' CHECK (side IN ('old', 'new', 'file')),
	start_line      INTEGER NOT NULL DEFAULT 0,
	end_line        INTEGER NOT NULL DEFAULT 0,
	line_content    TEXT NOT NULL DEFAULT '',
	body            TEXT NOT NULL,
	status          TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved')),
	resolution_note TEXT NOT NULL DEFAULT '',
	resolved_by     TEXT NOT NULL DEFAULT '',
	resolved_at     TEXT NOT NULL DEFAULT '',
	created_at      TEXT NOT NULL,
	updated_at      TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_git_comments_project ON git_comments(project_id, status, file_path COLLATE NOCASE, start_line, created_at);
`

// Store owns the SQLite persistence layer and is registered directly as a Wails v3 service.
type Store struct {
	db      *sql.DB
	dataDir string
}

// DataDir returns the directory containing the database and associated Steel config files (~/.steel).
func (s *Store) DataDir() string {
	if s == nil {
		return ""
	}
	return s.dataDir
}

// Open initializes the SQLite database at dbPath, creating parent directories and tables if needed.
func Open(dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("%w: database path is required", ErrInvalidInput)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	// Apply pragmas in the DSN so every opened connection enforces foreign keys and WAL mode.
	escapedPath := (&url.URL{Path: filepath.ToSlash(dbPath)}).EscapedPath()
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", escapedPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Single open connection avoids SQLITE_BUSY write contention in embedded desktop usage.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize schema: %w", err)
	}

	if err := migrateProjectsIfNeeded(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate projects: %w", err)
	}

	if err := migrateTicketsIfNeeded(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate tickets: %w", err)
	}

	if err := migrateChatsIfNeeded(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate chats: %w", err)
	}

	if err := migratePendingApprovalsIfNeeded(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate pending approvals: %w", err)
	}

	st := &Store{db: db, dataDir: filepath.Dir(dbPath)}
	// Ensure config.json exists in ~/.steel synced with any previously persisted settings.
	if _, err := os.Stat(st.configFilePath()); os.IsNotExist(err) {
		if cfg, err := st.GetModelConfig(); err == nil {
			_ = st.writeConfigFile(cfg)
		}
	}
	return st, nil
}

// Close closes the underlying SQLite database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// migrateProjectsIfNeeded adds the Kanban status column to pre-existing projects tables.
func migrateProjectsIfNeeded(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(projects)`)
	if err != nil {
		return err
	}
	defer rows.Close()

	hasStatus := false
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if name == "status" {
			hasStatus = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasStatus {
		if _, err := db.Exec(`ALTER TABLE projects ADD COLUMN status TEXT NOT NULL DEFAULT 'indefinite'`); err != nil {
			return err
		}
	}
	return nil
}

// migrateTicketsIfNeeded upgrades legacy constraints and adds closed_at and images_json.
func migrateTicketsIfNeeded(db *sql.DB) error {
	var ddl string
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'tickets'`).Scan(&ddl)
	if err != nil {
		return err
	}
	if strings.Contains(ddl, "importance") && strings.Contains(ddl, "'cancelled'") && strings.Contains(ddl, "'asap'") {
		if !strings.Contains(ddl, "images_json") {
			if _, err := db.Exec(`ALTER TABLE tickets ADD COLUMN images_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
				return err
			}
		}
		if !strings.Contains(ddl, "closed_at") {
			if _, err := db.Exec(`ALTER TABLE tickets ADD COLUMN closed_at TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
			if _, err := db.Exec(`UPDATE tickets SET closed_at = updated_at WHERE status IN ('done', 'cancelled') AND closed_at = ''`); err != nil {
				return err
			}
		}
		return nil
	}

	// SQLite requires foreign_keys OFF while rebuilding a referenced table.
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { _, _ = db.Exec(`PRAGMA foreign_keys = ON`) }()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`ALTER TABLE tickets RENAME TO tickets_old`); err != nil {
		return err
	}
	if _, err := tx.Exec(ticketsTableDDL); err != nil {
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO tickets (id, project_id, parent_id, title, status, importance, urgency, description, documentation, context, created_at, updated_at, closed_at)
		SELECT
			id,
			project_id,
			parent_id,
			title,
			CASE WHEN status IN ('todo', 'blocked', 'in_progress', 'cancelled', 'done') THEN status ELSE 'todo' END,
			'valuable',
			CASE urgency
				WHEN 'low' THEN 'later'
				WHEN 'medium' THEN 'this_week'
				WHEN 'high' THEN 'today'
				WHEN 'critical' THEN 'asap'
				WHEN 'later' THEN 'later'
				WHEN 'this_week' THEN 'this_week'
				WHEN 'today' THEN 'today'
				WHEN 'asap' THEN 'asap'
				ELSE 'later'
			END,
			description,
			documentation,
			context,
			created_at,
			updated_at,
			CASE WHEN status IN ('done', 'cancelled') THEN updated_at ELSE '' END
		FROM tickets_old
	`)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DROP TABLE tickets_old`); err != nil {
		return err
	}
	return tx.Commit()
}

// migratePendingApprovalsIfNeeded rebuilds the table to widen its action CHECK and add tool columns.
// Nothing references pending_approvals, so the rebuild does not need foreign keys turned off.
func migratePendingApprovalsIfNeeded(db *sql.DB) error {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'pending_approvals'`).Scan(&ddl); err != nil {
		return err
	}
	if strings.Contains(ddl, "'tool'") {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range []string{
		`ALTER TABLE pending_approvals RENAME TO pending_approvals_old`,
		`DROP INDEX IF EXISTS idx_pending_approvals_chat`,
		pendingApprovalsTableDDL,
		`INSERT INTO pending_approvals (id, chat_id, message_id, action, ticket_id, ticket_title, target_status, created_at)
		 SELECT id, chat_id, message_id, action, ticket_id, ticket_title, target_status, created_at FROM pending_approvals_old`,
		`DROP TABLE pending_approvals_old`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ServiceShutdown implements Wails v3's shutdown lifecycle hook to close SQLite cleanly on exit.
func (s *Store) ServiceShutdown() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// --- Projects ---

func (s *Store) CreateProject(in CreateProjectInput) (Project, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Project{}, fmt.Errorf("%w: project name is required", ErrInvalidInput)
	}
	folder, err := validateFolder(in.Folder)
	if err != nil {
		return Project{}, err
	}
	status := in.Status
	if status == "" {
		status = ProjectStatusIndefinite
	}
	if !status.Valid() {
		return Project{}, fmt.Errorf("%w: invalid project status %q", ErrInvalidInput, status)
	}

	now := nowUTC()
	p := Project{
		ID:            newID(),
		Name:          name,
		Folder:        folder,
		Status:        status,
		Description:   in.Description,
		Documentation: in.Documentation,
		Context:       in.Context,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	_, err = s.db.Exec(
		`INSERT INTO projects (id, name, folder, status, description, documentation, context, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Folder, p.Status, p.Description, p.Documentation, p.Context, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return Project{}, mapConstraintError(err)
	}
	return p, nil
}

func (s *Store) GetProject(id string) (Project, error) {
	row := s.db.QueryRow(
		`SELECT id, name, folder, status, description, documentation, context, created_at, updated_at
		 FROM projects WHERE id = ?`,
		id,
	)
	p, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, fmt.Errorf("project %q: %w", id, ErrNotFound)
	}
	return p, err
}

func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(
		`SELECT id, name, folder, status, description, documentation, context, created_at, updated_at
		 FROM projects ORDER BY updated_at DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	projects := make([]Project, 0)
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func (s *Store) UpdateProject(id string, in UpdateProjectInput) (Project, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Project{}, fmt.Errorf("%w: project name is required", ErrInvalidInput)
	}
	folder, err := validateFolder(in.Folder)
	if err != nil {
		return Project{}, err
	}
	status := in.Status
	if status == "" {
		existing, err := s.GetProject(id)
		if err != nil {
			return Project{}, err
		}
		status = existing.Status
		if status == "" {
			status = ProjectStatusIndefinite
		}
	}
	if !status.Valid() {
		return Project{}, fmt.Errorf("%w: invalid project status %q", ErrInvalidInput, status)
	}

	in.Folder, in.Status = folder, status
	return s.writeProjectUpdate(id, name, &in)
}

// RenameProject changes only the display name, even if the folder is offline.
func (s *Store) RenameProject(id, name string) (Project, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Project{}, fmt.Errorf("%w: project name is required", ErrInvalidInput)
	}
	return s.writeProjectUpdate(id, name, nil)
}

// A nil details argument leaves other fields untouched, including concurrent edits.
func (s *Store) writeProjectUpdate(id, name string, details *UpdateProjectInput) (Project, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()

	now := nowUTC()
	var res sql.Result
	if details == nil {
		res, err = tx.Exec(`UPDATE projects SET name = ?, updated_at = ? WHERE id = ?`, name, now, id)
	} else {
		res, err = tx.Exec(
			`UPDATE projects
			 SET name = ?, folder = ?, status = ?, description = ?, documentation = ?, context = ?, updated_at = ?
			 WHERE id = ?`,
			name, details.Folder, details.Status, details.Description, details.Documentation, details.Context, now, id,
		)
	}
	if err != nil {
		return Project{}, mapConstraintError(err)
	}
	if err := requireAffected(res, "project", id); err != nil {
		return Project{}, err
	}
	// Keep the project's default index page title/slug aligned if the project was renamed.
	if targetSlug := SlugifyPageTitle(name); targetSlug != "" {
		_, err = tx.Exec(
			`UPDATE project_pages
			 SET title = ?, slug = ?, updated_at = ?
			 WHERE project_id = ? AND is_index = 1
			   AND NOT EXISTS (
			     SELECT 1 FROM project_pages p2
			     WHERE p2.project_id = project_pages.project_id AND p2.slug = ? AND p2.id != project_pages.id
			   )`,
			name, targetSlug, now, id, targetSlug,
		)
		if err != nil {
			return Project{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Project{}, err
	}
	return s.GetProject(id)
}

func (s *Store) DeleteProject(id string) error {
	res, err := s.db.Exec(`DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if err := requireAffected(res, "project", id); err != nil {
		return err
	}
	// Clean up Steel-owned asset folders for this project (never touches the user's project directory).
	if s.dataDir != "" && id != "" && filepath.Base(id) == id && id != "." && id != ".." {
		_ = os.RemoveAll(filepath.Join(s.dataDir, "knowledge", id))
		_ = os.RemoveAll(filepath.Join(s.dataDir, "chat-attachments", id))
	}
	return nil
}

// --- Tickets & Subtasks ---

func (s *Store) CreateTicket(in CreateTicketInput) (Ticket, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Ticket{}, fmt.Errorf("%w: ticket title is required", ErrInvalidInput)
	}
	if strings.TrimSpace(in.ProjectID) == "" {
		return Ticket{}, fmt.Errorf("%w: project id is required", ErrInvalidInput)
	}
	if !in.Status.Valid() {
		return Ticket{}, fmt.Errorf("%w: invalid ticket status %q", ErrInvalidInput, in.Status)
	}
	if !in.Importance.Valid() {
		return Ticket{}, fmt.Errorf("%w: invalid ticket importance %q", ErrInvalidInput, in.Importance)
	}
	if !in.Urgency.Valid() {
		return Ticket{}, fmt.Errorf("%w: invalid ticket urgency %q", ErrInvalidInput, in.Urgency)
	}

	if err := s.ensureProjectExists(in.ProjectID); err != nil {
		return Ticket{}, err
	}

	parentID := cleanOptionalID(in.ParentID)
	if parentID != nil {
		if err := s.validateParentTicket(in.ProjectID, "", *parentID); err != nil {
			return Ticket{}, err
		}
	}

	images, err := s.ticketImagesJSON(in.ProjectID, in.Images)
	if err != nil {
		return Ticket{}, err
	}
	now := nowUTC()
	closedAt := ""
	if isClosedStatus(in.Status) {
		closedAt = now
	}
	t := Ticket{
		ID:            newID(),
		ProjectID:     in.ProjectID,
		ParentID:      parentID,
		Title:         title,
		Status:        in.Status,
		Importance:    in.Importance,
		Urgency:       in.Urgency,
		Description:   in.Description,
		Images:        in.Images,
		Documentation: in.Documentation,
		Context:       in.Context,
		CreatedAt:     now,
		UpdatedAt:     now,
		ClosedAt:      closedAt,
	}

	_, err = s.db.Exec(
		`INSERT INTO tickets (id, project_id, parent_id, title, status, importance, urgency, description, documentation, context, created_at, updated_at, closed_at, images_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(?, '[]'))`,
		t.ID, t.ProjectID, t.ParentID, t.Title, t.Status, t.Importance, t.Urgency,
		t.Description, t.Documentation, t.Context, t.CreatedAt, t.UpdatedAt, t.ClosedAt, images,
	)
	if err != nil {
		return Ticket{}, err
	}
	return t, nil
}

func (s *Store) GetTicket(id string) (Ticket, error) {
	row := s.db.QueryRow(
		`SELECT id, project_id, parent_id, title, status, importance, urgency, description, documentation, context, created_at, updated_at, closed_at, images_json
		 FROM tickets WHERE id = ?`,
		id,
	)
	t, err := scanTicket(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Ticket{}, fmt.Errorf("ticket %q: %w", id, ErrNotFound)
	}
	return t, err
}

// ListProjectTickets returns top-level tasks for a project (excluding subtasks).
func (s *Store) ListProjectTickets(projectID string) ([]Ticket, error) {
	if err := s.ensureProjectExists(projectID); err != nil {
		return nil, err
	}
	return s.queryTickets(
		`SELECT id, project_id, parent_id, title, status, importance, urgency, description, documentation, context, created_at, updated_at, closed_at, images_json
		 FROM tickets WHERE project_id = ? AND parent_id IS NULL ORDER BY created_at ASC, id ASC`,
		projectID,
	)
}

// ListSubtasks returns child subtasks of a top-level ticket.
func (s *Store) ListSubtasks(ticketID string) ([]Ticket, error) {
	if err := s.ensureTopLevelTicket(ticketID, "subtasks cannot have subtasks"); err != nil {
		return nil, err
	}
	return s.queryTickets(
		`SELECT id, project_id, parent_id, title, status, importance, urgency, description, documentation, context, created_at, updated_at, closed_at, images_json
		 FROM tickets WHERE parent_id = ? ORDER BY created_at ASC, id ASC`,
		ticketID,
	)
}

func (s *Store) UpdateTicket(id string, in UpdateTicketInput) (Ticket, error) {
	existing, err := s.GetTicket(id)
	if err != nil {
		return Ticket{}, err
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Ticket{}, fmt.Errorf("%w: ticket title is required", ErrInvalidInput)
	}
	if !in.Status.Valid() {
		return Ticket{}, fmt.Errorf("%w: invalid ticket status %q", ErrInvalidInput, in.Status)
	}
	if !in.Importance.Valid() {
		return Ticket{}, fmt.Errorf("%w: invalid ticket importance %q", ErrInvalidInput, in.Importance)
	}
	if !in.Urgency.Valid() {
		return Ticket{}, fmt.Errorf("%w: invalid ticket urgency %q", ErrInvalidInput, in.Urgency)
	}

	parentID := cleanOptionalID(in.ParentID)
	if parentID != nil {
		if err := s.validateParentTicket(existing.ProjectID, id, *parentID); err != nil {
			return Ticket{}, err
		}
	}

	images, err := s.ticketImagesJSON(existing.ProjectID, in.Images)
	if err != nil {
		return Ticket{}, err
	}
	now := nowUTC()
	closedAt := ""
	if isClosedStatus(in.Status) {
		if existing.Status != in.Status || existing.ClosedAt == "" {
			closedAt = now
		} else {
			closedAt = existing.ClosedAt
		}
	}
	res, err := s.db.Exec(
		`UPDATE tickets
		 SET parent_id = ?, title = ?, status = ?, importance = ?, urgency = ?, description = ?, documentation = ?, context = ?, updated_at = ?, closed_at = ?,
		     images_json = COALESCE(?, images_json)
		 WHERE id = ?`,
		parentID, title, in.Status, in.Importance, in.Urgency, in.Description, in.Documentation, in.Context, now, closedAt, images, id,
	)
	if err != nil {
		return Ticket{}, err
	}
	if err := requireAffected(res, "ticket", id); err != nil {
		return Ticket{}, err
	}
	return s.GetTicket(id)
}

func (s *Store) DeleteTicket(id string) error {
	res, err := s.db.Exec(`DELETE FROM tickets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res, "ticket", id)
}

// --- Prompt History ---

// RecordProjectPrompt appends a prompt directly to a project's own prompt history.
func (s *Store) RecordProjectPrompt(projectID, prompt, response string) (PromptEntry, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return PromptEntry{}, fmt.Errorf("%w: prompt text is required", ErrInvalidInput)
	}
	if err := s.ensureProjectExists(projectID); err != nil {
		return PromptEntry{}, err
	}

	pid := projectID
	entry := PromptEntry{
		ID:        newID(),
		ProjectID: &pid,
		Prompt:    prompt,
		Response:  response,
		CreatedAt: nowUTC(),
	}

	_, err := s.db.Exec(
		`INSERT INTO prompts (id, project_id, ticket_id, prompt, response, created_at)
		 VALUES (?, ?, NULL, ?, ?, ?)`,
		entry.ID, entry.ProjectID, entry.Prompt, entry.Response, entry.CreatedAt,
	)
	if err != nil {
		return PromptEntry{}, err
	}
	return entry, nil
}

// ListProjectPrompts returns prompts used directly with a project (ticket and subtask prompts excluded).
func (s *Store) ListProjectPrompts(projectID string) ([]PromptEntry, error) {
	if err := s.ensureProjectExists(projectID); err != nil {
		return nil, err
	}
	return s.queryPrompts(
		`SELECT id, project_id, ticket_id, prompt, response, created_at
		 FROM prompts WHERE project_id = ? ORDER BY created_at ASC, id ASC`,
		projectID,
	)
}

// RecordTicketPrompt appends a prompt directly to a top-level ticket's prompt history (subtasks rejected).
func (s *Store) RecordTicketPrompt(ticketID, prompt, response string) (PromptEntry, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return PromptEntry{}, fmt.Errorf("%w: prompt text is required", ErrInvalidInput)
	}
	if err := s.ensureTopLevelTicket(ticketID, "subtasks cannot have prompts"); err != nil {
		return PromptEntry{}, err
	}

	tid := ticketID
	entry := PromptEntry{
		ID:        newID(),
		TicketID:  &tid,
		Prompt:    prompt,
		Response:  response,
		CreatedAt: nowUTC(),
	}

	_, err := s.db.Exec(
		`INSERT INTO prompts (id, project_id, ticket_id, prompt, response, created_at)
		 VALUES (?, NULL, ?, ?, ?, ?)`,
		entry.ID, entry.TicketID, entry.Prompt, entry.Response, entry.CreatedAt,
	)
	if err != nil {
		return PromptEntry{}, err
	}
	return entry, nil
}

// ListTicketPrompts returns prompts used directly with a top-level ticket (subtasks rejected).
func (s *Store) ListTicketPrompts(ticketID string) ([]PromptEntry, error) {
	if err := s.ensureTopLevelTicket(ticketID, "subtasks cannot have prompt history"); err != nil {
		return nil, err
	}
	return s.queryPrompts(
		`SELECT id, project_id, ticket_id, prompt, response, created_at
		 FROM prompts WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`,
		ticketID,
	)
}

// --- Helpers ---

func validateFolder(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: project folder is required", ErrInvalidInput)
	}
	abs, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("%w: invalid folder path: %v", ErrInvalidInput, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("%w: project folder must exist: %v", ErrInvalidInput, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: project folder path is not a directory", ErrInvalidInput)
	}
	return abs, nil
}

func (s *Store) ensureProjectExists(id string) error {
	var exists int
	err := s.db.QueryRow(`SELECT 1 FROM projects WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("project %q: %w", id, ErrNotFound)
	}
	return err
}

// ensureTopLevelTicket checks the ticket exists and is not a subtask.
func (s *Store) ensureTopLevelTicket(id, subtaskErrMsg string) error {
	var parentID sql.NullString
	err := s.db.QueryRow(`SELECT parent_id FROM tickets WHERE id = ?`, id).Scan(&parentID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("ticket %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if parentID.Valid {
		return fmt.Errorf("%w: %s", ErrInvalidInput, subtaskErrMsg)
	}
	return nil
}

// validateParentTicket enforces a flat 2-level hierarchy (project -> ticket -> subtask):
// parent must be a top-level ticket in the same project, and a ticket being demoted to a subtask
// cannot already own subtasks or prompt history.
func (s *Store) validateParentTicket(projectID, ticketID, parentID string) error {
	if ticketID != "" && ticketID == parentID {
		return fmt.Errorf("%w: ticket cannot be its own parent", ErrInvalidInput)
	}

	var pProjectID string
	var pParentID sql.NullString
	err := s.db.QueryRow(`SELECT project_id, parent_id FROM tickets WHERE id = ?`, parentID).Scan(&pProjectID, &pParentID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("parent ticket %q: %w", parentID, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if pProjectID != projectID {
		return fmt.Errorf("%w: parent ticket belongs to a different project", ErrInvalidInput)
	}
	if pParentID.Valid {
		return fmt.Errorf("%w: subtasks cannot have subtasks", ErrInvalidInput)
	}

	if ticketID != "" {
		var childCount int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM tickets WHERE parent_id = ?`, ticketID).Scan(&childCount); err != nil {
			return err
		}
		if childCount > 0 {
			return fmt.Errorf("%w: a ticket with subtasks cannot become a subtask", ErrInvalidInput)
		}
		var promptCount int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM prompts WHERE ticket_id = ?`, ticketID).Scan(&promptCount); err != nil {
			return err
		}
		if promptCount > 0 {
			return fmt.Errorf("%w: a ticket with prompt history cannot become a subtask", ErrInvalidInput)
		}
	}
	return nil
}

func (s *Store) queryTickets(query string, args ...any) ([]Ticket, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tickets := make([]Ticket, 0)
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		tickets = append(tickets, t)
	}
	return tickets, rows.Err()
}

func (s *Store) queryPrompts(query string, args ...any) ([]PromptEntry, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]PromptEntry, 0)
	for rows.Next() {
		var e PromptEntry
		var projectID, ticketID sql.NullString
		if err := rows.Scan(&e.ID, &projectID, &ticketID, &e.Prompt, &e.Response, &e.CreatedAt); err != nil {
			return nil, err
		}
		if projectID.Valid {
			v := projectID.String
			e.ProjectID = &v
		}
		if ticketID.Valid {
			v := ticketID.String
			e.TicketID = &v
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanProject(sc scanner) (Project, error) {
	var p Project
	err := sc.Scan(&p.ID, &p.Name, &p.Folder, &p.Status, &p.Description, &p.Documentation, &p.Context, &p.CreatedAt, &p.UpdatedAt)
	if p.Status == "" {
		p.Status = ProjectStatusIndefinite
	}
	return p, err
}

func isClosedStatus(status TicketStatus) bool {
	return status == StatusDone || status == StatusCancelled
}

func scanTicket(sc scanner) (Ticket, error) {
	var t Ticket
	var parentID sql.NullString
	var images string
	err := sc.Scan(
		&t.ID, &t.ProjectID, &parentID, &t.Title, &t.Status, &t.Importance, &t.Urgency,
		&t.Description, &t.Documentation, &t.Context, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt, &images,
	)
	if err != nil {
		return Ticket{}, err
	}
	if err := json.Unmarshal([]byte(images), &t.Images); err != nil {
		return Ticket{}, fmt.Errorf("decode task images: %w", err)
	}
	if parentID.Valid {
		v := parentID.String
		t.ParentID = &v
	}
	return t, nil
}

func cleanOptionalID(v *string) *string {
	if v == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*v)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func requireAffected(res sql.Result, entity, id string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s %q: %w", entity, id, ErrNotFound)
	}
	return nil
}

func mapConstraintError(err error) error {
	if strings.Contains(err.Error(), "UNIQUE constraint failed: projects.folder") {
		return ErrDuplicateFolder
	}
	return err
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b[:])
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}
