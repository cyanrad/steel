package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// GitCommentStatus represents the resolution state of a local agent-only git comment.
type GitCommentStatus string

const (
	GitCommentOpen     GitCommentStatus = "open"
	GitCommentResolved GitCommentStatus = "resolved"
)

func (st GitCommentStatus) Valid() bool {
	return st == GitCommentOpen || st == GitCommentResolved
}

// GitCommentSide identifies which side of a diff hunk a comment is anchored to.
type GitCommentSide string

const (
	GitCommentSideNew  GitCommentSide = "new"
	GitCommentSideOld  GitCommentSide = "old"
	GitCommentSideFile GitCommentSide = "file"
)

func (sd GitCommentSide) Valid() bool {
	return sd == GitCommentSideNew || sd == GitCommentSideOld || sd == GitCommentSideFile
}

const maxGitCommentLineContentRunes = 2000

// GitComment is a local PR-style inline review comment stored in Steel for agents.
// It is never pushed to GitHub or any remote PR.
type GitComment struct {
	ID             string           `json:"id"`
	ProjectID      string           `json:"projectId"`
	WorkDir        string           `json:"workDir"`
	Branch         string           `json:"branch"`
	PRNumber       int              `json:"prNumber"`
	FilePath       string           `json:"filePath"`
	Side           GitCommentSide   `json:"side"`
	StartLine      int              `json:"startLine"`
	EndLine        int              `json:"endLine"`
	LineContent    string           `json:"lineContent"`
	Body           string           `json:"body"`
	Status         GitCommentStatus `json:"status"`
	ResolutionNote string           `json:"resolutionNote"`
	ResolvedBy     string           `json:"resolvedBy"`
	ResolvedAt     string           `json:"resolvedAt"`
	CreatedAt      string           `json:"createdAt"`
	UpdatedAt      string           `json:"updatedAt"`
}

// CreateGitCommentInput defines fields for creating a local git review comment.
type CreateGitCommentInput struct {
	ProjectID   string         `json:"projectId"`
	WorkDir     string         `json:"workDir"`
	Branch      string         `json:"branch"`
	PRNumber    int            `json:"prNumber"`
	FilePath    string         `json:"filePath"`
	Side        GitCommentSide `json:"side"`
	StartLine   int            `json:"startLine"`
	EndLine     int            `json:"endLine"`
	LineContent string         `json:"lineContent"`
	Body        string         `json:"body"`
}

func normalizeGitCommentWorkDir(projectFolder, workDir string) string {
	wd := strings.TrimSpace(workDir)
	if wd == "" {
		return ""
	}
	cleanWD := filepath.Clean(wd)
	cleanRoot := filepath.Clean(strings.TrimSpace(projectFolder))
	if cleanRoot != "" {
		if runtime.GOOS == "windows" {
			if strings.EqualFold(cleanWD, cleanRoot) {
				return ""
			}
		} else if cleanWD == cleanRoot {
			return ""
		}
	}
	return cleanWD
}

func normalizeGitCommentLineContent(raw string) string {
	trimmed := strings.TrimRight(raw, "\r\n")
	runes := []rune(trimmed)
	if len(runes) <= maxGitCommentLineContentRunes {
		return trimmed
	}
	return string(runes[:maxGitCommentLineContentRunes-1]) + "…"
}

func scanGitComment(scan func(dest ...any) error) (GitComment, error) {
	var c GitComment
	var side, status string
	if err := scan(
		&c.ID,
		&c.ProjectID,
		&c.WorkDir,
		&c.Branch,
		&c.PRNumber,
		&c.FilePath,
		&side,
		&c.StartLine,
		&c.EndLine,
		&c.LineContent,
		&c.Body,
		&status,
		&c.ResolutionNote,
		&c.ResolvedBy,
		&c.ResolvedAt,
		&c.CreatedAt,
		&c.UpdatedAt,
	); err != nil {
		return GitComment{}, err
	}
	c.Side = GitCommentSide(side)
	c.Status = GitCommentStatus(status)
	return c, nil
}

const gitCommentSelectColumns = `id, project_id, work_dir, branch, pr_number, file_path, side, start_line, end_line, line_content, body, status, resolution_note, resolved_by, resolved_at, created_at, updated_at`

// CreateGitComment stores a new local PR-style review comment for a project.
func (s *Store) CreateGitComment(in CreateGitCommentInput) (GitComment, error) {
	project, err := s.GetProject(strings.TrimSpace(in.ProjectID))
	if err != nil {
		return GitComment{}, err
	}
	normWorkDir := normalizeGitCommentWorkDir(project.Folder, in.WorkDir)
	baseDir := project.Folder
	if normWorkDir != "" {
		baseDir = normWorkDir
	}
	normPath := NormalizeFileContextPath(baseDir, in.FilePath)
	if normPath == "" {
		normPath = NormalizeFileContextPath(project.Folder, in.FilePath)
	}
	if normPath == "" {
		return GitComment{}, fmt.Errorf("%w: file path is required", ErrInvalidInput)
	}

	body := strings.TrimSpace(in.Body)
	if body == "" {
		return GitComment{}, fmt.Errorf("%w: comment body is required", ErrInvalidInput)
	}

	side := in.Side
	if side == "" {
		if in.StartLine <= 0 && in.EndLine <= 0 {
			side = GitCommentSideFile
		} else {
			side = GitCommentSideNew
		}
	}
	if !side.Valid() {
		return GitComment{}, fmt.Errorf("%w: invalid comment side %q", ErrInvalidInput, side)
	}

	startLine := in.StartLine
	endLine := in.EndLine
	if side == GitCommentSideFile {
		startLine = 0
		endLine = 0
	} else {
		if startLine < 0 {
			startLine = 0
		}
		if endLine < 0 {
			endLine = 0
		}
		if startLine == 0 && endLine > 0 {
			startLine = endLine
		}
		if endLine == 0 && startLine > 0 {
			endLine = startLine
		}
		if startLine > endLine {
			startLine, endLine = endLine, startLine
		}
		if startLine == 0 {
			side = GitCommentSideFile
		}
	}

	prNumber := in.PRNumber
	if prNumber < 0 {
		prNumber = 0
	}

	now := nowUTC()
	comment := GitComment{
		ID:          newID(),
		ProjectID:   project.ID,
		WorkDir:     normWorkDir,
		Branch:      strings.TrimSpace(in.Branch),
		PRNumber:    prNumber,
		FilePath:    normPath,
		Side:        side,
		StartLine:   startLine,
		EndLine:     endLine,
		LineContent: normalizeGitCommentLineContent(in.LineContent),
		Body:        body,
		Status:      GitCommentOpen,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	_, err = s.db.Exec(
		`INSERT INTO git_comments (
			id, project_id, work_dir, branch, pr_number, file_path, side,
			start_line, end_line, line_content, body, status,
			resolution_note, resolved_by, resolved_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', '', ?, ?)`,
		comment.ID, comment.ProjectID, comment.WorkDir, comment.Branch, comment.PRNumber,
		comment.FilePath, string(comment.Side), comment.StartLine, comment.EndLine,
		comment.LineContent, comment.Body, string(comment.Status),
		comment.CreatedAt, comment.UpdatedAt,
	)
	if err != nil {
		return GitComment{}, err
	}
	return comment, nil
}

// GetGitComment retrieves a single local git comment by ID.
func (s *Store) GetGitComment(id string) (GitComment, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return GitComment{}, fmt.Errorf("%w: comment id is required", ErrInvalidInput)
	}
	row := s.db.QueryRow(`SELECT `+gitCommentSelectColumns+` FROM git_comments WHERE id = ?`, id)
	c, err := scanGitComment(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return GitComment{}, ErrNotFound
	}
	return c, err
}

// ListGitComments lists local git comments for a project, optionally filtered by status ("open", "resolved", or "all"/"").
func (s *Store) ListGitComments(projectID, status string) ([]GitComment, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("%w: project id is required", ErrInvalidInput)
	}

	filter := strings.ToLower(strings.TrimSpace(status))
	var (
		rows *sql.Rows
		err  error
	)
	switch filter {
	case "", "all":
		rows, err = s.db.Query(
			`SELECT `+gitCommentSelectColumns+`
			 FROM git_comments
			 WHERE project_id = ?
			 ORDER BY CASE status WHEN 'open' THEN 0 ELSE 1 END ASC, file_path COLLATE NOCASE ASC, start_line ASC, created_at ASC`,
			projectID,
		)
	case string(GitCommentOpen), string(GitCommentResolved):
		rows, err = s.db.Query(
			`SELECT `+gitCommentSelectColumns+`
			 FROM git_comments
			 WHERE project_id = ? AND status = ?
			 ORDER BY file_path COLLATE NOCASE ASC, start_line ASC, created_at ASC`,
			projectID, filter,
		)
	default:
		return nil, fmt.Errorf("%w: invalid comment status filter %q", ErrInvalidInput, status)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	comments := make([]GitComment, 0)
	for rows.Next() {
		c, err := scanGitComment(rows.Scan)
		if err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return comments, nil
}

// CountOpenGitComments returns the count of unresolved local git comments for a project.
func (s *Store) CountOpenGitComments(projectID string) (int, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return 0, nil
	}
	var count int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM git_comments WHERE project_id = ? AND status = 'open'`,
		projectID,
	).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// UpdateGitComment updates the body text of an existing local git comment.
func (s *Store) UpdateGitComment(id, body string) (GitComment, error) {
	id = strings.TrimSpace(id)
	trimmed := strings.TrimSpace(body)
	if id == "" {
		return GitComment{}, fmt.Errorf("%w: comment id is required", ErrInvalidInput)
	}
	if trimmed == "" {
		return GitComment{}, fmt.Errorf("%w: comment body is required", ErrInvalidInput)
	}
	now := nowUTC()
	res, err := s.db.Exec(
		`UPDATE git_comments SET body = ?, updated_at = ? WHERE id = ?`,
		trimmed, now, id,
	)
	if err != nil {
		return GitComment{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return GitComment{}, ErrNotFound
	}
	return s.GetGitComment(id)
}

// ResolveGitComment marks a local git comment resolved with an optional resolution note and resolver ("user" or "agent").
func (s *Store) ResolveGitComment(id, resolutionNote, resolvedBy string) (GitComment, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return GitComment{}, fmt.Errorf("%w: comment id is required", ErrInvalidInput)
	}
	by := strings.TrimSpace(resolvedBy)
	if by == "" {
		by = "user"
	}
	note := strings.TrimSpace(resolutionNote)
	now := nowUTC()
	res, err := s.db.Exec(
		`UPDATE git_comments
		 SET status = 'resolved', resolution_note = ?, resolved_by = ?, resolved_at = ?, updated_at = ?
		 WHERE id = ?`,
		note, by, now, now, id,
	)
	if err != nil {
		return GitComment{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return GitComment{}, ErrNotFound
	}
	return s.GetGitComment(id)
}

// ReopenGitComment reopens a previously resolved local git comment.
func (s *Store) ReopenGitComment(id string) (GitComment, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return GitComment{}, fmt.Errorf("%w: comment id is required", ErrInvalidInput)
	}
	now := nowUTC()
	res, err := s.db.Exec(
		`UPDATE git_comments
		 SET status = 'open', resolution_note = '', resolved_by = '', resolved_at = '', updated_at = ?
		 WHERE id = ?`,
		now, id,
	)
	if err != nil {
		return GitComment{}, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return GitComment{}, ErrNotFound
	}
	return s.GetGitComment(id)
}

// DeleteGitComment permanently removes a local git comment.
func (s *Store) DeleteGitComment(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: comment id is required", ErrInvalidInput)
	}
	res, err := s.db.Exec(`DELETE FROM git_comments WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearResolvedGitComments deletes all resolved local git comments for a project.
func (s *Store) ClearResolvedGitComments(projectID string) (int64, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return 0, fmt.Errorf("%w: project id is required", ErrInvalidInput)
	}
	res, err := s.db.Exec(`DELETE FROM git_comments WHERE project_id = ? AND status = 'resolved'`, projectID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
