package storage

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestStoreCRUDAndPathSafety(t *testing.T) {
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	p, err := st.CreateProject("岭南书院建筑设计")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "岭南书院建筑设计" || p.Editor.Width != 1280 || p.Editor.FPS != 24 {
		t.Fatalf("新建项目默认值异常: %+v", p)
	}

	updated, err := st.UpdateProject(p.ID, func(cur *Project) error {
		cur.Name = "岭南书院建筑设计-终稿"
		cur.Designs = append(cur.Designs, DesignNode{
			ID: "node_1", Kind: "overview", Title: "鸟瞰全景",
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "岭南书院建筑设计-终稿" || len(updated.Designs) != 1 {
		t.Fatalf("更新项目失败: %+v", updated)
	}

	list, err := st.ListProjects()
	if err != nil || len(list) != 1 {
		t.Fatalf("列举项目失败: len=%d err=%v", len(list), err)
	}

	// 路径穿越拦截测试
	badPaths := []string{"../secret", "../../etc/passwd", "/etc/passwd", ".", ""}
	for _, bp := range badPaths {
		if _, err := st.SafeMediaPath(p.ID, bp); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("路径 %q 应当被拦截，实际 err=%v", bp, err)
		}
	}
	if _, err := st.ProjectDir("../evil"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("非法项目 ID 应当被拦截")
	}

	good, err := st.SafeMediaPath(p.ID, "images/a.png")
	if err != nil || filepath.Base(good) != "a.png" {
		t.Fatalf("合法路径解析失败: %s err=%v", good, err)
	}

	if err := st.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetProject(p.ID); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("删除后应返回 ErrProjectNotFound, 实际 %v", err)
	}
}
