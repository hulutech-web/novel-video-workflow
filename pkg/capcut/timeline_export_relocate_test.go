package capcut

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRelocateDraftPaths 验证安装到剪映草稿目录后，素材路径会从导出目录重写到草稿目录内
func TestRelocateDraftPaths(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "output", "jianying", "proj")
	dst := filepath.Join(base, "Movies", "draft", "proj")
	for _, d := range []string{filepath.Join(src, "images"), filepath.Join(src, "audio"), dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	img := filepath.Join(src, "images", "shot_001.png")
	aud := filepath.Join(src, "audio", "shot_001.wav")
	for _, f := range []string{img, aud} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info := map[string]interface{}{
		"materials": map[string]interface{}{
			"videos": []interface{}{map[string]interface{}{"path": img, "material_name": "shot_001.png"}},
			"audios": []interface{}{map[string]interface{}{"path": aud, "name": "shot_001.wav"}},
		},
		"duration": 1000,
	}
	b, _ := json.Marshal(info)
	if err := os.WriteFile(filepath.Join(dst, "draft_info.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	agency := map[string]interface{}{
		"marterials": []interface{}{
			map[string]interface{}{"source_path": img, "use_converter": true},
			map[string]interface{}{"source_path": aud, "use_converter": true},
		},
		"use_converter": false,
	}
	ab, _ := json.Marshal(agency)
	if err := os.WriteFile(filepath.Join(dst, "draft_agency_config.json"), ab, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := relocateDraftPaths(dst, src, dst); err != nil {
		t.Fatalf("relocateDraftPaths: %v", err)
	}

	raw, _ := os.ReadFile(filepath.Join(dst, "draft_info.json"))
	var got struct {
		Materials struct {
			Videos []struct{ Path string } `json:"videos"`
			Audios []struct{ Path string } `json:"audios"`
		} `json:"materials"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	wantImg := filepath.Join(dst, "images", "shot_001.png")
	wantAud := filepath.Join(dst, "audio", "shot_001.wav")
	if got.Materials.Videos[0].Path != wantImg {
		t.Errorf("video path = %q, want %q", got.Materials.Videos[0].Path, wantImg)
	}
	if got.Materials.Audios[0].Path != wantAud {
		t.Errorf("audio path = %q, want %q", got.Materials.Audios[0].Path, wantAud)
	}
	if strings.Contains(string(raw), src) {
		t.Errorf("draft_info.json 仍包含导出目录路径 %s", src)
	}
	araw, _ := os.ReadFile(filepath.Join(dst, "draft_agency_config.json"))
	var ag struct {
		Materials []struct {
			SourcePath string `json:"source_path"`
		} `json:"marterials"`
	}
	if err := json.Unmarshal(araw, &ag); err != nil {
		t.Fatal(err)
	}
	for _, m := range ag.Materials {
		if strings.Contains(m.SourcePath, src) {
			t.Errorf("agency source_path 未重写: %s", m.SourcePath)
		}
		if !strings.HasPrefix(m.SourcePath, dst) {
			t.Errorf("agency source_path 不在草稿目录内: %s", m.SourcePath)
		}
	}
}
