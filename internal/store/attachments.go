package store

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"steel/internal/tabular"
)

var safeAssetName = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// ChatAttachmentsDir returns the directory storing image attachments for a project's chats.
func (s *Store) ChatAttachmentsDir(projectID string) string {
	return filepath.Join(s.DataDir(), "chat-attachments", projectID)
}

// SaveChatAttachment decodes a base64 image payload, stores it under ~/.steel/chat-attachments/<projectId>/,
// and returns a ChatAttachment record ready to attach to a prompt and render in the UI.
func (s *Store) SaveChatAttachment(projectID, filename, base64Data string) (ChatAttachment, error) {
	if err := s.ensureProjectExists(projectID); err != nil {
		return ChatAttachment{}, err
	}

	raw := strings.TrimSpace(base64Data)
	detectedExt := ""
	mimeType := "image/png"
	if strings.HasPrefix(raw, "data:") {
		if comma := strings.Index(raw, ","); comma >= 0 {
			header := strings.ToLower(raw[:comma])
			switch {
			case strings.Contains(header, "image/png"):
				detectedExt = ".png"
				mimeType = "image/png"
			case strings.Contains(header, "image/jpeg"), strings.Contains(header, "image/jpg"):
				detectedExt = ".jpg"
				mimeType = "image/jpeg"
			case strings.Contains(header, "image/gif"):
				detectedExt = ".gif"
				mimeType = "image/gif"
			case strings.Contains(header, "image/webp"):
				detectedExt = ".webp"
				mimeType = "image/webp"
			case strings.Contains(header, "image/svg"):
				detectedExt = ".svg"
				mimeType = "image/svg+xml"
			case strings.Contains(header, "image/bmp"):
				detectedExt = ".bmp"
				mimeType = "image/bmp"
			case strings.Contains(header, "text/csv"):
				detectedExt = ".csv"
				mimeType = "text/csv"
			case strings.Contains(header, "text/tab-separated-values"):
				detectedExt = ".tsv"
				mimeType = "text/tab-separated-values"
			case strings.Contains(header, "spreadsheetml.sheet"):
				detectedExt = ".xlsx"
				mimeType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
			}
			raw = raw[comma+1:]
		}
	}

	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return ChatAttachment{}, fmt.Errorf("%w: invalid base64 attachment data", ErrInvalidInput)
	}
	return s.saveAttachmentBytes(projectID, filename, data, detectedExt, mimeType)
}

// SaveGeneratedImage stores a snapshot, not a reference to a mutable provider artifact.
// Keep this a package function, not a Wails service method.
func SaveGeneratedImage(s *Store, projectID, filename string, data []byte) (ChatAttachment, error) {
	if err := s.ensureProjectExists(projectID); err != nil {
		return ChatAttachment{}, err
	}
	mime := http.DetectContentType(data)
	ext := map[string]string{
		"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp",
		"image/gif": ".gif", "image/bmp": ".bmp",
	}[mime]
	if ext == "" {
		return ChatAttachment{}, fmt.Errorf("%w: expected a raster image", ErrInvalidInput)
	}
	name := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename)) + ext
	return s.saveAttachmentBytes(projectID, name, data, ext, mime)
}

// ModelMIME identifies the single-file formats supported by the chat viewer.
func ModelMIME(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".glb":
		return "model/gltf-binary"
	case ".gltf":
		return "model/gltf+json"
	case ".obj":
		return "model/obj"
	case ".stl":
		return "model/stl"
	}
	return ""
}

func SaveGeneratedModel(s *Store, projectID, filename string, data []byte) (ChatAttachment, error) {
	if err := s.ensureProjectExists(projectID); err != nil {
		return ChatAttachment{}, err
	}
	mime := ModelMIME(filename)
	if mime == "" {
		return ChatAttachment{}, fmt.Errorf("%w: unsupported model format", ErrInvalidInput)
	}
	return s.saveAttachmentBytes(projectID, filename, data, strings.ToLower(filepath.Ext(filename)), mime)
}

func (s *Store) saveAttachmentBytes(projectID, filename string, data []byte, detectedExt, mimeType string) (ChatAttachment, error) {
	if len(data) == 0 {
		return ChatAttachment{}, fmt.Errorf("%w: empty attachment data", ErrInvalidInput)
	}
	if len(data) > 20*1024*1024 {
		return ChatAttachment{}, fmt.Errorf("%w: attachment exceeds 20MB limit", ErrInvalidInput)
	}

	cleanName := strings.TrimSpace(filepath.Base(filename))
	if cleanName == "" || cleanName == "." || cleanName == "/" {
		cleanName = "image.png"
	}

	ext := strings.ToLower(filepath.Ext(cleanName))
	switch ext {
	case ".png":
		mimeType = "image/png"
	case ".jpg", ".jpeg":
		mimeType = "image/jpeg"
	case ".gif":
		mimeType = "image/gif"
	case ".webp":
		mimeType = "image/webp"
	case ".svg":
		mimeType = "image/svg+xml"
	case ".bmp":
		mimeType = "image/bmp"
	case ".csv":
		mimeType = "text/csv"
	case ".tsv":
		mimeType = "text/tab-separated-values"
	case ".xlsx":
		mimeType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	default:
		if detectedExt != "" {
			ext = detectedExt
		} else {
			ext = ".png"
			mimeType = "image/png"
		}
	}

	stem := strings.TrimSuffix(cleanName, filepath.Ext(cleanName))
	stem = strings.Trim(safeAssetName.ReplaceAllString(strings.ToLower(stem), "-"), "-")
	if stem == "" {
		stem = "image"
	}
	if len(stem) > 40 {
		stem = stem[:40]
	}

	id := newID()
	savedName := fmt.Sprintf("%s-%s%s", stem, id[:8], ext)
	dir := s.ChatAttachmentsDir(projectID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ChatAttachment{}, fmt.Errorf("create chat attachments dir: %w", err)
	}
	fullPath := filepath.Join(dir, savedName)
	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		return ChatAttachment{}, fmt.Errorf("write chat attachment: %w", err)
	}

	return ChatAttachment{
		ID:       id,
		Name:     cleanName,
		FileName: savedName,
		MimeType: mimeType,
		URL:      "/chat-assets/" + url.PathEscape(projectID) + "/" + url.PathEscape(savedName),
	}, nil
}

// A nil image list leaves existing ticket images alone on non-image edits.
func (s *Store) ticketImagesJSON(projectID string, images []ChatAttachment) (*string, error) {
	if images == nil {
		return nil, nil
	}
	seen := make(map[string]bool, len(images))
	for _, image := range images {
		expectedURL := "/chat-assets/" + url.PathEscape(projectID) + "/" + url.PathEscape(image.FileName)
		if image.ID == "" || seen[image.ID] || image.URL != expectedURL || !strings.HasPrefix(image.MimeType, "image/") {
			return nil, fmt.Errorf("%w: invalid task image %q", ErrInvalidInput, image.Name)
		}
		seen[image.ID] = true
		switch strings.ToLower(filepath.Ext(image.FileName)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp":
		default:
			return nil, fmt.Errorf("%w: unsupported task image %q", ErrInvalidInput, image.Name)
		}
		if _, err := s.ResolveChatAttachmentPath(projectID, image.FileName); err != nil {
			return nil, fmt.Errorf("task image %q: %w", image.Name, err)
		}
	}
	data, err := json.Marshal(images)
	if err != nil {
		return nil, err
	}
	text := string(data)
	return &text, nil
}

// ResolveChatAttachmentPath validates and returns the on-disk path for a saved chat attachment.
func (s *Store) ResolveChatAttachmentPath(projectID, filename string) (string, error) {
	pid := strings.TrimSpace(projectID)
	fname := strings.TrimSpace(filename)
	if pid == "" || fname == "" || filepath.Base(pid) != pid || filepath.Base(fname) != fname || strings.Contains(pid, "..") || strings.Contains(fname, "..") {
		return "", ErrNotFound
	}
	full := filepath.Join(s.ChatAttachmentsDir(pid), fname)
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return "", ErrNotFound
	}
	return full, nil
}

// EnsureChatAttachmentsForProject ensures draft attachments carried across projects exist inside
// targetProjectID's attachment directory so agent reads, table previews, and URLs remain valid.
func EnsureChatAttachmentsForProject(s *Store, targetProjectID string, attachments []ChatAttachment) []ChatAttachment {
	if s == nil || len(attachments) == 0 {
		return attachments
	}
	pid := strings.TrimSpace(targetProjectID)
	if pid == "" || filepath.Base(pid) != pid || strings.Contains(pid, "..") {
		return attachments
	}
	out := make([]ChatAttachment, len(attachments))
	for i, att := range attachments {
		out[i] = att
		fname := strings.TrimSpace(att.FileName)
		if fname == "" || filepath.Base(fname) != fname || strings.Contains(fname, "..") {
			continue
		}
		if _, err := s.ResolveChatAttachmentPath(pid, fname); err == nil {
			out[i].URL = "/chat-assets/" + url.PathEscape(pid) + "/" + url.PathEscape(fname)
			continue
		}
		// Extract the source project ID from /chat-assets/<srcProjectId>/<fileName> and copy into targetProjectID.
		const prefix = "/chat-assets/"
		if !strings.HasPrefix(att.URL, prefix) {
			continue
		}
		rest := strings.TrimPrefix(att.URL, prefix)
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) != 2 {
			continue
		}
		srcProjectID, err := url.PathUnescape(parts[0])
		if err != nil || srcProjectID == "" || srcProjectID == pid {
			continue
		}
		srcPath, err := s.ResolveChatAttachmentPath(srcProjectID, fname)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(srcPath)
		if err != nil {
			continue
		}
		dstDir := s.ChatAttachmentsDir(pid)
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			continue
		}
		dstPath := filepath.Join(dstDir, fname)
		if err := os.WriteFile(dstPath, data, 0o644); err != nil {
			continue
		}
		out[i].URL = "/chat-assets/" + url.PathEscape(pid) + "/" + url.PathEscape(fname)
	}
	return out
}

// ReadChatAttachmentTable parses an attached CSV, TSV, or XLSX file into structured tabular sheets.
func (s *Store) ReadChatAttachmentTable(projectID, filename string) (tabular.TableData, error) {
	fullPath, err := s.ResolveChatAttachmentPath(projectID, filename)
	if err != nil {
		return tabular.TableData{}, err
	}
	if tabular.DetectFormat(fullPath) == "" {
		return tabular.TableData{}, fmt.Errorf("%w: not a supported tabular file", ErrInvalidInput)
	}
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return tabular.TableData{}, fmt.Errorf("read tabular attachment: %w", err)
	}
	return tabular.ParseBytes(fullPath, data)
}

// ReadProjectTable parses a CSV, TSV, or XLSX file inside the project folder or active workDir.
func (s *Store) ReadProjectTable(projectID, workDir, filePath string) (tabular.TableData, error) {
	proj, err := s.GetProject(projectID)
	if err != nil {
		return tabular.TableData{}, err
	}
	baseDir := strings.TrimSpace(workDir)
	if baseDir == "" {
		baseDir = strings.TrimSpace(proj.Folder)
	}
	if baseDir == "" {
		return tabular.TableData{}, fmt.Errorf("%w: project folder is not configured", ErrInvalidInput)
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return tabular.TableData{}, err
	}
	absBase = filepath.Clean(absBase)

	cleanRel := strings.TrimSpace(filePath)
	if cleanRel == "" {
		return tabular.TableData{}, fmt.Errorf("%w: file path is required", ErrInvalidInput)
	}
	var target string
	if filepath.IsAbs(cleanRel) {
		target = filepath.Clean(cleanRel)
	} else {
		target = filepath.Clean(filepath.Join(absBase, filepath.FromSlash(cleanRel)))
	}
	rel, err := filepath.Rel(absBase, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return tabular.TableData{}, fmt.Errorf("%w: path escapes project directory", ErrInvalidInput)
	}
	if tabular.DetectFormat(target) == "" {
		return tabular.TableData{}, fmt.Errorf("%w: not a supported tabular file", ErrInvalidInput)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return tabular.TableData{}, err
	}
	return tabular.ParseBytes(target, data)
}
