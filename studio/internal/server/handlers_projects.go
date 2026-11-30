package server

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"srvor-studio/internal/pdf"
	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
)

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListProjects()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": list})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求 JSON 无效: "+err.Error())
		return
	}
	p, err := s.store.CreateProject(req.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"project": p})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": p})
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求 JSON 无效: "+err.Error())
		return
	}
	p, err := s.store.UpdateProject(r.PathValue("id"), func(cur *storage.Project) error {
		if n := strings.TrimSpace(req.Name); n != "" {
			cur.Name = n
		}
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": p})
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteProject(r.PathValue("id")); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleUploadPDF(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	projDir, err := s.store.ProjectDir(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if _, err := s.store.GetProject(id); err != nil {
		writeStoreError(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "上传表单解析失败或文件超出上限: "+err.Error())
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		file, hdr, err = r.FormFile("pdf")
		if err != nil {
			writeError(w, http.StatusBadRequest, "请提供 PDF 文件字段 file")
			return
		}
	}
	defer file.Close()

	pdfDir := filepath.Join(projDir, "pdf")
	_ = os.MkdirAll(pdfDir, 0o755)
	pdfPath := filepath.Join(pdfDir, "source.pdf")
	dst, err := os.Create(pdfPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建 PDF 文件失败: "+err.Error())
		return
	}
	_, copyErr := io.Copy(dst, file)
	_ = dst.Close()
	if copyErr != nil {
		writeError(w, http.StatusInternalServerError, "保存 PDF 文件失败: "+copyErr.Error())
		return
	}

	info, err := pdf.RenderAndExtract(r.Context(), s.cfg.PdftoppmBin, s.cfg.PdftotextBin, id, projDir, pdfPath, hdr.Filename)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.store.UpdateProject(id, func(cur *storage.Project) error {
		cur.PDF = info
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": updated, "pdf": info})
}

func (s *Server) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	proj, err := s.store.GetProject(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if proj.PDF == nil || len(proj.PDF.Pages) == 0 {
		writeError(w, http.StatusBadRequest, "请先上传并解析设计作业 PDF 文件")
		return
	}
	projDir, _ := s.store.ProjectDir(id)

	var req struct {
		PageNums    []int  `json:"page_nums"`
		PageRange   string `json:"page_range"`
		Instruction string `json:"instruction"`
	}
	_ = decodeJSON(w, r, &req)

	selectedPages := filterPages(proj.PDF.Pages, req.PageNums, req.PageRange)
	if len(selectedPages) == 0 {
		writeError(w, http.StatusBadRequest, "所选页码范围内没有有效页面")
		return
	}

	t := s.tasks.Submit("analyze", "多模态解析设计作业 PDF", map[string]any{
		"project_id": id,
		"page_count": len(selectedPages),
	}, s.cfg.LLMTimeout, func(ctx context.Context) (map[string]any, error) {
		tid := tasks.TaskIDFromContext(ctx)
		res, err := s.ai.AnalyzePDF(ctx, projDir, selectedPages, req.Instruction, func(pct int, detail string) {
			s.tasks.SetProgress(tid, "analyzing", "Qwen3.8 多模态解析中", detail, pct)
		})
		if err != nil {
			return nil, err
		}
		if _, err := s.store.UpdateProject(id, func(cur *storage.Project) error {
			cur.Analysis = res.Analysis
			cur.Designs = res.Designs
			return nil
		}); err != nil {
			return nil, err
		}
		return map[string]any{"node_count": len(res.Designs)}, nil
	})

	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": t.ID, "task": t})
}
