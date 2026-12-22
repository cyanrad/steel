package agent

import (
	"bytes"
	"encoding/binary"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"steel/internal/store"
)

const modelPreviewInstructions = "[Steel 3D Preview]\nWhen creating a 3D model, include its workspace-relative path in backticks in your final reply for an interactive chat preview. Prefer a self-contained, uncompressed GLB with embedded textures. Embedded glTF, OBJ geometry and STL also work (20 MiB per file). For other deliverables, export a supported preview alongside the requested file when possible.\n[/Steel 3D Preview]\n\n"

var modelRequest = regexp.MustCompile(`(?i)\b(?:3d|glb|gltf|stl|obj|blender|cad|mesh|sculpture)\b`)

func modelPreviewPrefix(prompt string) string {
	if modelRequest.MatchString(prompt) {
		return modelPreviewInstructions
	}
	return ""
}

// Look only for files the agent identifies in its reply, never scan the workspace.
var modelPathRE = regexp.MustCompile(`(?i)(?:\x60([^\x60\r\n]+\.(?:glb|gltf|obj|stl))\x60|\]\(<?([^<>\r\n)]+\.(?:glb|gltf|obj|stl))>?\))`)
var objVertexRE = regexp.MustCompile(`(?m)^[ \t]*v[ \t]+[-+.0-9]`)

func collectModelPreviews(st *store.Store, projectID, workDir string, started time.Time, reply string) []store.ChatAttachment {
	if st == nil || workDir == "" {
		return nil
	}
	var models []store.ChatAttachment
	seen := make(map[string]bool)
	for _, match := range modelPathRE.FindAllStringSubmatch(reply, 32) {
		path := match[1]
		if path == "" {
			decoded, err := url.PathUnescape(match[2])
			if err != nil {
				continue
			}
			path = decoded
		}
		path = filepath.FromSlash(path)
		if !filepath.IsAbs(path) {
			if !filepath.IsLocal(path) {
				continue
			}
			path = filepath.Join(workDir, path)
		}
		key := strings.ToLower(filepath.Clean(path))
		if seen[key] {
			continue
		}
		seen[key] = true
		data := readGeneratedFile([]string{workDir}, started, path)
		if !looksLikeModel(path, data) {
			continue
		}
		if model, err := store.SaveGeneratedModel(st, projectID, path, data); err == nil {
			models = append(models, model)
		}
	}
	return models
}

// Reject unrelated files (notably Windows object files) before saving a copy.
// The viewer handles full parsing and reports unsupported features in place.
func looksLikeModel(path string, data []byte) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".glb":
		return len(data) >= 20 && string(data[:4]) == "glTF" && int(binary.LittleEndian.Uint32(data[8:])) == len(data)
	case ".gltf":
		return bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) && bytes.Contains(data, []byte(`"asset"`))
	case ".obj":
		return !bytes.Contains(data, []byte{0}) && objVertexRE.Match(data)
	case ".stl":
		return bytes.HasPrefix(bytes.TrimSpace(data), []byte("solid")) ||
			(len(data) >= 84 && uint64(len(data)) == 84+50*uint64(binary.LittleEndian.Uint32(data[80:])))
	}
	return false
}
