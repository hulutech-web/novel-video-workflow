// Package subtitle 提供基于实际音频时长的字幕与时间轴生成能力（不依赖 Aegisub）。
package subtitle

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Cue 一条字幕
type Cue struct {
	Index int           `json:"index"`
	Start time.Duration `json:"-"`
	End   time.Duration `json:"-"`
	Text  string        `json:"text"`
	StartMs int64       `json:"start_ms"`
	EndMs   int64       `json:"end_ms"`
}

// ShotTiming 一个镜头的时间轴信息
type ShotTiming struct {
	ShotID   int           `json:"shot_id"`
	Text     string        `json:"text"`
	Audio    string        `json:"audio"`
	Image    string        `json:"image"`
	Duration time.Duration `json:"-"`
	Start    time.Duration `json:"-"`
	End      time.Duration `json:"-"`
	StartMs  int64         `json:"start_ms"`
	EndMs    int64         `json:"end_ms"`
}

// WavDuration 解析 WAV 文件头计算时长（支持 PCM / float / 扩展 fmt 块）
func WavDuration(path string) (time.Duration, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0, fmt.Errorf("不是合法的 WAV 文件: %s", path)
	}
	var byteRate uint32
	var dataSize uint32
	offset := 12
	for offset+8 <= len(data) {
		chunkID := string(data[offset : offset+4])
		chunkSize := binary.LittleEndian.Uint32(data[offset+4 : offset+8])
		body := offset + 8
		switch chunkID {
		case "fmt ":
			if body+12 <= len(data) {
				byteRate = binary.LittleEndian.Uint32(data[body+8 : body+12])
			}
		case "data":
			dataSize = chunkSize
			// data 块之后可能还有 LIST 等，直接结束
		}
		if chunkID == "data" {
			break
		}
		next := body + int(chunkSize)
		if chunkSize%2 == 1 {
			next++
		}
		if next <= offset {
			break
		}
		offset = next
	}
	if byteRate == 0 {
		return 0, fmt.Errorf("WAV 缺少有效的 fmt 块: %s", path)
	}
	if dataSize == 0 || int(dataSize) > len(data) {
		// 有些写入器未回填 data size，用剩余字节兜底
		dataSize = uint32(len(data) - 44)
		if dataSize < 0 {
			dataSize = 0
		}
	}
	seconds := float64(dataSize) / float64(byteRate)
	return time.Duration(seconds * float64(time.Second)), nil
}

// BuildTimeline 按镜头顺序累加音频时长与镜头间静音，得到每个镜头的起止时间
func BuildTimeline(items []ShotTiming, silenceMs int) []ShotTiming {
	gap := time.Duration(silenceMs) * time.Millisecond
	cursor := time.Duration(0)
	out := make([]ShotTiming, len(items))
	for i, it := range items {
		it.Start = cursor
		it.End = cursor + it.Duration
		it.StartMs = it.Start.Milliseconds()
		it.EndMs = it.End.Milliseconds()
		out[i] = it
		cursor = it.End
		if i < len(items)-1 {
			cursor += gap
		}
	}
	return out
}

// TotalDuration 时间轴总时长（含末尾镜头）
func TotalDuration(timeline []ShotTiming) time.Duration {
	if len(timeline) == 0 {
		return 0
	}
	return timeline[len(timeline)-1].End
}

// BuildSRT 根据时间轴生成 SRT 内容。长旁白会按 maxCharsPerLine 折行，并按字数比例拆成多条字幕。
func BuildSRT(timeline []ShotTiming, maxCharsPerLine int) string {
	if maxCharsPerLine <= 0 {
		maxCharsPerLine = 16
	}
	var cues []Cue
	idx := 1
	for _, shot := range timeline {
		text := strings.TrimSpace(shot.Text)
		if text == "" || shot.Duration <= 0 {
			continue
		}
		runes := []rune(text)
		// 每个镜头最多显示 2 行，超过则拆成多条字幕
		perCue := maxCharsPerLine * 2
		var chunks [][]rune
		for start := 0; start < len(runes); start += perCue {
			end := start + perCue
			if end > len(runes) {
				end = len(runes)
			}
			chunks = append(chunks, runes[start:end])
		}
		totalChars := len(runes)
		cursor := shot.Start
		for _, ch := range chunks {
			frac := float64(len(ch)) / float64(totalChars)
			dur := time.Duration(float64(shot.Duration) * frac)
			if dur <= 0 {
				dur = time.Millisecond
			}
			end := cursor + dur
			if end > shot.End {
				end = shot.End
			}
			cues = append(cues, Cue{
				Index:   idx,
				Start:   cursor,
				End:     end,
				Text:    wrapText(ch, maxCharsPerLine),
				StartMs: cursor.Milliseconds(),
				EndMs:   end.Milliseconds(),
			})
			idx++
			cursor = end
		}
	}

	var b strings.Builder
	for _, c := range cues {
		b.WriteString(fmt.Sprintf("%d\n%s --> %s\n%s\n\n", c.Index, formatSRTTime(c.Start), formatSRTTime(c.End), c.Text))
	}
	return b.String()
}

// wrapText 按每行最多 maxChars 个字符折行（中文按字计），优先在标点后断行
func wrapText(runes []rune, maxChars int) string {
	if len(runes) <= maxChars {
		return string(runes)
	}
	var lines []string
	start := 0
	for start < len(runes) {
		end := start + maxChars
		if end >= len(runes) {
			lines = append(lines, strings.TrimSpace(string(runes[start:])))
			break
		}
		breakAt := -1
		for i := end - 1; i >= start+maxChars/2; i-- {
			if isBreakPunct(runes[i]) {
				breakAt = i + 1
				break
			}
		}
		if breakAt <= start {
			breakAt = end
		}
		lines = append(lines, strings.TrimSpace(string(runes[start:breakAt])))
		start = breakAt
	}
	return strings.Join(lines, "\n")
}

func isBreakPunct(r rune) bool {
	return strings.ContainsRune("，。！？；：、,.!?;:—…", r)
}

func formatSRTTime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	ms := d.Milliseconds()
	h := ms / 3600000
	ms %= 3600000
	m := ms / 60000
	ms %= 60000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

// WriteSRT 写入 SRT 文件
func WriteSRT(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// WriteTimeline 写入 timeline.json
func WriteTimeline(path string, timeline []ShotTiming, total time.Duration) error {
	payload := struct {
		TotalMs   int64        `json:"total_ms"`
		TotalSec  float64      `json:"total_sec"`
		Shots     []ShotTiming `json:"shots"`
	}{
		TotalMs:  total.Milliseconds(),
		TotalSec: total.Seconds(),
		Shots:    timeline,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
