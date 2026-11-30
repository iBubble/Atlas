package server

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"srvor-studio/internal/pdf"
	"srvor-studio/internal/storage"
)

func (s *Server) handleUpdateDesigns(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Designs []storage.DesignNode `json:"designs"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求 JSON 无效: "+err.Error())
		return
	}
	updated, err := s.store.UpdateProject(id, func(cur *storage.Project) error {
		oldMap := make(map[string]storage.DesignNode, len(cur.Designs))
		for _, d := range cur.Designs {
			oldMap[d.ID] = d
		}
		merged := make([]storage.DesignNode, 0, len(req.Designs))
		for i, n := range req.Designs {
			if strings.TrimSpace(n.ID) == "" {
				n.ID = storage.NewID("node")
			}
			n.Order = i + 1
			if prev, ok := oldMap[n.ID]; ok {
				if len(n.Images) == 0 && len(prev.Images) > 0 {
					n.Images = prev.Images
				}
				if n.ActiveImageID == "" {
					n.ActiveImageID = prev.ActiveImageID
				}
				if len(n.Videos) == 0 && len(prev.Videos) > 0 {
					n.Videos = prev.Videos
				}
				if n.ActiveVideoID == "" {
					n.ActiveVideoID = prev.ActiveVideoID
				}
				if n.RefImageURL == "" {
					n.RefImageURL = prev.RefImageURL
				}
			}
			if n.Images == nil {
				n.Images = []storage.MediaAsset{}
			}
			if n.Videos == nil {
				n.Videos = []storage.MediaAsset{}
			}
			merged = append(merged, n)
		}
		cur.Designs = merged
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": updated, "designs": updated.Designs})
}

func (s *Server) handleCropNodeRef(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nodeID := r.PathValue("nodeId")
	var req struct {
		PageNum int     `json:"page_num"`
		X       float64 `json:"x"`
		Y       float64 `json:"y"`
		W       float64 `json:"w"`
		H       float64 `json:"h"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "裁切参数 JSON 无效: "+err.Error())
		return
	}
	if req.PageNum <= 0 {
		req.PageNum = 1
	}
	srcRel := fmt.Sprintf("pages/page_%03d.png", req.PageNum)
	srcPath, err := s.store.SafeMediaPath(id, srcRel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的页码路径")
		return
	}
	filename := fmt.Sprintf("crop_%s_%s.png", nodeID, storage.NewID("r"))
	dstPath, err := s.store.SafeMediaPath(id, filepath.Join("refs", filename))
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的目标路径")
		return
	}
	if err := pdf.CropImage(srcPath, dstPath, req.X, req.Y, req.W, req.H); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	refURL := fmt.Sprintf("/media/%s/refs/%s", id, filename)
	var updatedNode *storage.DesignNode
	_, err = s.store.UpdateProject(id, func(cur *storage.Project) error {
		for i := range cur.Designs {
			if cur.Designs[i].ID == nodeID {
				cur.Designs[i].RefImageURL = refURL
				cp := cur.Designs[i]
				updatedNode = &cp
				return nil
			}
		}
		return fmt.Errorf("未找到设计节点 %s", nodeID)
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ref_image_url": refURL, "node": updatedNode})
}

func (s *Server) handleUploadNodeRef(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nodeID := r.PathValue("nodeId")
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "上传表单解析失败: "+err.Error())
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		file, hdr, err = r.FormFile("image")
		if err != nil {
			writeError(w, http.StatusBadRequest, "请上传参考图字段 file 或 image")
			return
		}
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	if ext != ".jpg" && ext != ".jpeg" && ext != ".webp" {
		ext = ".png"
	}
	filename := fmt.Sprintf("upload_%s_%s%s", nodeID, storage.NewID("r"), ext)
	dstPath, err := s.store.SafeMediaPath(id, filepath.Join("refs", filename))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstPath), 0o755)
	out, err := os.Create(dstPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, copyErr := io.Copy(out, file)
	_ = out.Close()
	if copyErr != nil {
		writeError(w, http.StatusInternalServerError, copyErr.Error())
		return
	}

	refURL := fmt.Sprintf("/media/%s/refs/%s", id, filename)
	var updatedNode *storage.DesignNode
	_, err = s.store.UpdateProject(id, func(cur *storage.Project) error {
		for i := range cur.Designs {
			if cur.Designs[i].ID == nodeID {
				cur.Designs[i].RefImageURL = refURL
				cp := cur.Designs[i]
				updatedNode = &cp
				return nil
			}
		}
		return fmt.Errorf("未找到设计节点 %s", nodeID)
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ref_image_url": refURL, "node": updatedNode})
}

func (s *Server) handleSetNodeActive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nodeID := r.PathValue("nodeId")
	var req struct {
		ActiveImageID string `json:"active_image_id"`
		ActiveVideoID string `json:"active_video_id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "参数格式错误: "+err.Error())
		return
	}
	updated, err := s.store.UpdateProject(id, func(cur *storage.Project) error {
		for i := range cur.Designs {
			if cur.Designs[i].ID == nodeID {
				if req.ActiveImageID != "" {
					cur.Designs[i].ActiveImageID = req.ActiveImageID
				}
				if req.ActiveVideoID != "" {
					cur.Designs[i].ActiveVideoID = req.ActiveVideoID
				}
				return nil
			}
		}
		return fmt.Errorf("未找到设计节点 %s", nodeID)
	})
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": updated})
}

func filterPages(all []storage.PDFPage, nums []int, rangeStr string) []storage.PDFPage {
	want := make(map[int]bool)
	for _, n := range nums {
		if n > 0 {
			want[n] = true
		}
	}
	for _, seg := range strings.Split(strings.TrimSpace(rangeStr), ",") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if a, b, ok := strings.Cut(seg, "-"); ok {
			start, e1 := strconv.Atoi(strings.TrimSpace(a))
			end, e2 := strconv.Atoi(strings.TrimSpace(b))
			if e1 == nil && e2 == nil && start > 0 && end >= start {
				for p := start; p <= end; p++ {
					want[p] = true
				}
			}
		} else if n, err := strconv.Atoi(seg); err == nil && n > 0 {
			want[n] = true
		}
	}
	if len(want) == 0 {
		return all
	}
	var out []storage.PDFPage
	for _, p := range all {
		if want[p.PageNum] {
			out = append(out, p)
		}
	}
	return out
}
