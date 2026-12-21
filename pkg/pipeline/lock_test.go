package pipeline

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestAcquireLockExclusiveAndRelease(t *testing.T) {
	name := "test-lock-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	release, err := acquireLock(name, time.Second)
	if err != nil {
		t.Fatalf("首次获取锁失败: %v", err)
	}
	// 同一进程再次获取应超时失败（锁被占用）
	if _, err := acquireLock(name, 1500*time.Millisecond); err == nil {
		t.Fatal("锁被占用时不应获取成功")
	}
	release()
	release2, err := acquireLock(name, time.Second)
	if err != nil {
		t.Fatalf("释放后重新获取锁失败: %v", err)
	}
	release2()
}

func TestAcquireLockCleansStaleLock(t *testing.T) {
	name := "test-stale-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	lockPath := filepath.Join(os.TempDir(), "nvw-"+name+".lock")
	// 写入一个不存在的 pid，模拟持锁进程已退出
	if err := os.WriteFile(lockPath, []byte("999999\n"), 0o644); err != nil {
		t.Fatalf("写入陈旧锁失败: %v", err)
	}
	defer os.Remove(lockPath)
	release, err := acquireLock(name, 3*time.Second)
	if err != nil {
		t.Fatalf("应清理陈旧锁并获取成功: %v", err)
	}
	release()
}
