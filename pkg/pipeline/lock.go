package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// acquireLock 创建一个跨进程的独占锁文件，保证同一时刻只有一个流水线在驱动 IndexTTS
// （IndexTTS 在 MPS 上本身很吃内存/GPU，并发执行会明显卡顿甚至 OOM）。
// 若锁被占用则等待，直到超时。
func acquireLock(name string, wait time.Duration) (func(), error) {
	lockPath := filepath.Join(os.TempDir(), "nvw-"+name+".lock")
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n" + time.Now().Format(time.RFC3339))
			f.Close()
			release := func() {
				_ = os.Remove(lockPath)
			}
			return release, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("创建锁文件失败 %s: %w", lockPath, err)
		}
		// 清理陈旧锁（持锁进程已不存在）
		if data, rerr := os.ReadFile(lockPath); rerr == nil {
			lines := splitLines(string(data))
			if len(lines) > 0 {
				if pid, perr := strconv.Atoi(lines[0]); perr == nil && pid > 0 && !processAlive(pid) {
					_ = os.Remove(lockPath)
					continue
				}
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待 %s 锁超时（%s 被占用，可能有另一个流水线正在运行）", name, lockPath)
		}
		time.Sleep(2 * time.Second)
	}
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' || r == '\r' {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// Unix 上 signal 0 检查进程是否存在
	return p.Signal(syscall.Signal(0)) == nil
}
