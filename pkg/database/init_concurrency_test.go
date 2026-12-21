package database

import (
	"path/filepath"
	"sync"
	"testing"
)

// TestInitDBConcurrent 验证多个 goroutine 同时初始化同一个数据库不会因 AutoMigrate 竞态失败
func TestInitDBConcurrent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "concurrent.sqlite")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = InitDB(dbPath)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d InitDB 失败: %v", i, err)
		}
	}
	if DB == nil {
		t.Fatal("DB 未初始化")
	}
	// 幂等：再次调用应直接复用
	if err := InitDB(dbPath); err != nil {
		t.Fatalf("重复 InitDB 失败: %v", err)
	}
}
