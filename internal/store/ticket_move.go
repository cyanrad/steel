package store

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// MoveTicket moves a top-level ticket, together with its subtasks, to another project.
// Ticket images are copied into the target project's attachment folder so their URLs stay valid;
// the source files are left alone because chat messages may still reference them.
func (s *Store) MoveTicket(id, targetProjectID string) (Ticket, error) {
	targetProjectID = strings.TrimSpace(targetProjectID)
	if targetProjectID == "" {
		return Ticket{}, fmt.Errorf("%w: target project id is required", ErrInvalidInput)
	}
	existing, err := s.GetTicket(id)
	if err != nil {
		return Ticket{}, err
	}
	if existing.ParentID != nil {
		return Ticket{}, fmt.Errorf("%w: subtasks move with their parent ticket", ErrInvalidInput)
	}
	if existing.ProjectID == targetProjectID {
		return existing, nil
	}
	if err := s.ensureProjectExists(targetProjectID); err != nil {
		return Ticket{}, err
	}

	subtasks, err := s.ListSubtasks(id)
	if err != nil {
		return Ticket{}, err
	}
	moved := append([]Ticket{existing}, subtasks...)
	imagesByID := make(map[string]string, len(moved))
	for _, t := range moved {
		images, err := s.copyTicketImages(t.ProjectID, targetProjectID, t.Images)
		if err != nil {
			return Ticket{}, err
		}
		data, err := json.Marshal(images)
		if err != nil {
			return Ticket{}, err
		}
		imagesByID[t.ID] = string(data)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Ticket{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := nowUTC()
	for _, t := range moved {
		res, err := tx.Exec(
			`UPDATE tickets SET project_id = ?, images_json = ?, updated_at = ? WHERE id = ?`,
			targetProjectID, imagesByID[t.ID], now, t.ID,
		)
		if err != nil {
			return Ticket{}, err
		}
		if err := requireAffected(res, "ticket", t.ID); err != nil {
			return Ticket{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Ticket{}, err
	}
	return s.GetTicket(id)
}

// copyTicketImages copies ticket images from one project's attachment folder into another's.
func (s *Store) copyTicketImages(srcProjectID, dstProjectID string, images []ChatAttachment) ([]ChatAttachment, error) {
	out := make([]ChatAttachment, 0, len(images))
	for _, image := range images {
		srcPath, err := s.ResolveChatAttachmentPath(srcProjectID, image.FileName)
		if err != nil {
			return nil, fmt.Errorf("task image %q: %w", image.Name, err)
		}
		dstDir := s.ChatAttachmentsDir(dstProjectID)
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			return nil, fmt.Errorf("create chat attachments dir: %w", err)
		}
		if err := copyFileIfMissing(srcPath, filepath.Join(dstDir, image.FileName)); err != nil {
			return nil, fmt.Errorf("copy task image %q: %w", image.Name, err)
		}
		image.URL = "/chat-assets/" + url.PathEscape(dstProjectID) + "/" + url.PathEscape(image.FileName)
		out = append(out, image)
	}
	return out, nil
}

func copyFileIfMissing(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}
