package capcut

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// cleanPath 过滤路径中的控制字符（保留中文等 Unicode 字符）
func cleanPath(path string) string {
	var cleaned strings.Builder
	for _, r := range path {
		if r >= 32 || r == 10 || r == 13 || r == 9 {
			cleaned.WriteRune(r)
		}
	}
	return cleaned.String()
}

// findJianyingDraftFolder 查找剪映草稿文件夹
func findJianyingDraftFolder() (string, error) {
	possiblePaths := []string{
		filepath.Join(os.Getenv("HOME"), "Movies", "JianyingPro", "User Data", "Projects", "com.lveditor.draft"),
		filepath.Join(os.Getenv("HOME"), "Movies", "CapCut", "User Data", "Projects", "com.lveditor.draft"),
	}

	for _, path := range possiblePaths {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("未找到剪映草稿文件夹")
}

// AgencyConfig 剪映代理配置
type AgencyConfig struct {
	Materials       []map[string]interface{} `json:"marterials"`
	UseConverter    bool                     `json:"use_converter"`
	VideoResolution int                      `json:"video_resolution"`
}

// VirtualStore 虚拟存储配置
type VirtualStore struct {
	DraftMaterials []string      `json:"draft_materials"`
	VirtualStore   []interface{} `json:"draft_virtual_store"`
}

func emptyVirtualStore() *VirtualStore {
	return &VirtualStore{
		DraftMaterials: []string{},
		VirtualStore: []interface{}{
			map[string]interface{}{
				"type": 0,
				"value": []interface{}{
					map[string]interface{}{
						"creation_time": 0,
						"display_name":  "",
						"filter_type":   0,
						"id":            "",
						"import_time":   0,
						"sort_sub_type": 0,
						"sort_type":     0,
					},
				},
			},
			map[string]interface{}{
				"type":  1,
				"value": []interface{}{},
			},
		},
	}
}

// createVirtualStore 读取 draft_info.json 中的素材 ID，生成 draft_virtual_store
func createVirtualStore(draftInfoPath string) *VirtualStore {
	content, err := os.ReadFile(draftInfoPath)
	if err != nil {
		return emptyVirtualStore()
	}

	var data map[string]interface{}
	if err := json.Unmarshal(content, &data); err != nil {
		return emptyVirtualStore()
	}

	materialsInterface, ok := data["materials"]
	if !ok {
		return emptyVirtualStore()
	}
	materialsMap, ok := materialsInterface.(map[string]interface{})
	if !ok {
		return emptyVirtualStore()
	}

	var draftMaterials []string
	collect := func(key string) {
		listInterface, ok := materialsMap[key]
		if !ok {
			return
		}
		list, ok := listInterface.([]interface{})
		if !ok {
			return
		}
		for _, itemInterface := range list {
			item, ok := itemInterface.(map[string]interface{})
			if !ok {
				continue
			}
			if id, ok := item["id"].(string); ok {
				draftMaterials = append(draftMaterials, id)
			}
		}
	}
	collect("videos")
	collect("audios")
	collect("texts")

	valueItems := []interface{}{
		map[string]interface{}{
			"creation_time": 0,
			"display_name":  "",
			"filter_type":   0,
			"id":            "",
			"import_time":   0,
			"sort_sub_type": 0,
			"sort_type":     0,
		},
	}
	for _, id := range draftMaterials {
		valueItems = append(valueItems, map[string]interface{}{
			"creation_time": 0,
			"display_name":  "素材",
			"filter_type":   0,
			"id":            id,
			"import_time":   0,
			"sort_sub_type": 0,
			"sort_type":     0,
		})
	}

	return &VirtualStore{
		DraftMaterials: draftMaterials,
		VirtualStore: []interface{}{
			map[string]interface{}{
				"type":  0,
				"value": valueItems,
			},
			map[string]interface{}{
				"type":  1,
				"value": []interface{}{},
			},
		},
	}
}

// MetaInfo 元信息
type MetaInfo struct {
	Version string `json:"version"`
	Name    string `json:"name"`
}

// createMetaInfo 创建元信息
func createMetaInfo() *MetaInfo {
	return &MetaInfo{
		Version: "1.0",
		Name:    "Generated Project",
	}
}

func stringPtr(s string) *string    { return &s }
func float64Ptr(f float64) *float64 { return &f }

// copyFile 复制文件
func copyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destFile.Close()

	_, err = io.Copy(destFile, sourceFile)
	return err
}
