package pipeline

import (
	"context"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.uber.org/zap"

	"novel-video-workflow/pkg/tools/lmstudio"
)

// storyboardPromptVersion 分镜生成逻辑版本（变更后旧的 storyboard.json 会被重做）
const storyboardPromptVersion = "sb-v7"

// 说明：
// Z-Image-Engineer-V6 是面向「文生图提示词」微调的模型，擅长把一段中文场景描述扩写成英文绘图提示词，
// 但不擅长一次性输出复杂 JSON（容易退化成重复文本或把思考过程当答案）。
// 因此 S2 采用「确定性切分 + LM Studio 逐镜头生成英文提示词」的混合方案：
//   1. Go 侧按句子/分句把原文切分为目标数量的镜头，旁白直接摘取原文，保证中文、忠实原文、时长可控；
//   2. 每个镜头调用 LM Studio 生成英文 image_prompt，并先生成一次全片共用的 style_prefix。

const defaultStylePrefix = "cinematic film still, photorealistic, muted teal and amber palette, soft film grain, moody low-key lighting, deep shadows"

const imagePromptTmpl = `请把下面这个镜头改写成一段适合文生图模型的英文绘图提示词，要求：只描述一个连续画面（单一镜头），主体人物外貌与动作、环境与场景细节、一个明确的构图与镜头视角（如 wide shot 或 close-up，只选一个）、光线与色调、氛围；画面中不要出现任何文字、字幕、水印；60~90 个英文单词；只输出英文提示词本身，不要解释，不要分段。
统一画风（请保持一致）：%s
%s镜头内容：%s`

const negativePromptDefault = "text, watermark, logo, subtitles, extra fingers, deformed, blurry, low quality"

// computeTargetShots 根据字数与配置计算目标镜头数
func computeTargetShots(contentRunes, override int, minShots, maxShots int, per100 float64) int {
	if override > 0 {
		return override
	}
	n := int(math.Round(float64(contentRunes) / 100.0 * per100))
	if n < minShots {
		n = minShots
	}
	if maxShots > 0 && n > maxShots {
		n = maxShots
	}
	return n
}

// splitSentences 把中文文本切成句子，保留句末标点与随后的引号
func splitSentences(content string) []string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	var out []string
	var cur []rune
	flush := func() {
		s := strings.TrimSpace(string(cur))
		cur = cur[:0]
		if s != "" {
			out = append(out, s)
		}
	}
	isEnd := func(r rune) bool {
		switch r {
		case '。', '！', '？', '!', '?', '；', ';', '…':
			return true
		}
		return r == '\n'
	}
	isTrail := func(r rune) bool {
		switch r {
		case '”', '’', '」', '』', '》', '）', ')', '"', '\'':
			return true
		}
		return false
	}
	runes := []rune(content)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\n' {
			flush()
			continue
		}
		cur = append(cur, r)
		if isEnd(r) {
			// 吸收连续标点与后引号
			for i+1 < len(runes) {
				nr := runes[i+1]
				if isEnd(nr) || isTrail(nr) {
					cur = append(cur, nr)
					i++
					continue
				}
				break
			}
			flush()
		}
	}
	flush()
	return out
}

// splitClauses 把长句按逗号等切成分句（保留标点）
func splitClauses(sentence string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) == 0 {
			return
		}
		s := strings.TrimSpace(string(cur))
		cur = cur[:0]
		if s != "" {
			out = append(out, s)
		}
	}
	for _, r := range sentence {
		cur = append(cur, r)
		switch r {
		case '，', '、', '：', ',', '—':
			flush()
		}
	}
	flush()
	if len(out) == 0 {
		return []string{sentence}
	}
	return out
}

// partitionClauses 用动态规划把 clauses 合并成恰好 k 组，使各组长度尽量均衡
func partitionClauses(clauses []string, k int) [][]string {
	n := len(clauses)
	if n == 0 {
		return nil
	}
	if k <= 1 || k >= n {
		groups := make([][]string, n)
		for i, c := range clauses {
			groups[i] = []string{c}
		}
		return groups
	}
	lens := make([]int, n)
	total := 0
	for i, c := range clauses {
		lens[i] = utf8.RuneCountInString(c)
		total += lens[i]
	}
	avg := float64(total) / float64(k)

	const inf = 1e18
	// dp[i][j] = 前 i 个分句分成 j 组的最小代价
	dp := make([][]float64, n+1)
	prev := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]float64, k+1)
		prev[i] = make([]int, k+1)
		for j := range dp[i] {
			dp[i][j] = inf
		}
	}
	dp[0][0] = 0
	prefix := make([]int, n+1)
	for i := 0; i < n; i++ {
		prefix[i+1] = prefix[i] + lens[i]
	}
	cost := func(groupLen int) float64 {
		d := float64(groupLen) - avg
		c := d * d
		if groupLen < 8 {
			c += 1e6
		}
		if groupLen > 110 {
			c += 1e4 * float64(groupLen-110)
		}
		return c
	}
	for j := 1; j <= k; j++ {
		for i := j; i <= n; i++ {
			for p := j - 1; p < i; p++ {
				if dp[p][j-1] >= inf {
					continue
				}
				gl := prefix[i] - prefix[p]
				c := dp[p][j-1] + cost(gl)
				if c < dp[i][j] {
					dp[i][j] = c
					prev[i][j] = p
				}
			}
		}
	}
	// 回溯
	groups := make([][]string, 0, k)
	i, j := n, k
	for j > 0 && i > 0 {
		p := prev[i][j]
		groups = append(groups, clauses[p:i])
		i, j = p, j-1
	}
	for a, b := 0, len(groups)-1; a < b; a, b = a+1, b-1 {
		groups[a], groups[b] = groups[b], groups[a]
	}
	return groups
}

// isChapterHeading 判断是否为章节标题行（如 "第2章"、"第十二章 标题"）
func isChapterHeading(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > 20 {
		return false
	}
	runes := []rune(s)
	if runes[0] != '第' {
		return false
	}
	for _, r := range runes[1:] {
		if r >= '0' && r <= '9' {
			continue
		}
		switch r {
		case '一', '二', '三', '四', '五', '六', '七', '八', '九', '十', '百', '千', '零', '两',
			'章', '节', '回', '卷', ' ', '　', '：', ':', '、', '·':
			continue
		}
		// 标题行后接标题文字（如 "第2章 幽灵客栈"）时允许中文标题
		if r >= 0x4E00 && r <= 0x9FFF {
			continue
		}
		return false
	}
	// 必须包含章/节/回/卷之一
	for _, r := range runes {
		switch r {
		case '章', '节', '回', '卷':
			return true
		}
	}
	return false
}

// splitUnitInHalf 把一句话按逗号分句拆成两半（尽量均衡），用于句数不足时增加镜头
func splitUnitInHalf(unit string) (string, string, bool) {
	clauses := splitClauses(unit)
	if len(clauses) < 2 {
		return "", "", false
	}
	total := 0
	for _, c := range clauses {
		total += utf8.RuneCountInString(c)
	}
	half := total / 2
	acc := 0
	best := 1
	bestDiff := 1 << 30
	for i := 1; i < len(clauses); i++ {
		acc += utf8.RuneCountInString(clauses[i-1])
		diff := acc - half
		if diff < 0 {
			diff = -diff
		}
		if diff < bestDiff {
			bestDiff = diff
			best = i
		}
	}
	left := strings.TrimSpace(strings.Join(clauses[:best], ""))
	right := strings.TrimSpace(strings.Join(clauses[best:], ""))
	if left == "" || right == "" {
		return "", "", false
	}
	return left, right, true
}

// segmentNarration 确定性切分：按句子把原文切成目标数量的镜头旁白（直接取自原文）
func segmentNarration(content string, targetShots int) []string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	sentences := splitSentences(content)
	// 去掉开头的章节标题行（如 "第2章"）
	for len(sentences) > 0 && isChapterHeading(sentences[0]) {
		sentences = sentences[1:]
	}
	units := make([]string, 0, len(sentences))
	for _, s := range sentences {
		s = cleanNarration(s)
		if s != "" {
			units = append(units, s)
		}
	}
	if len(units) == 0 {
		return nil
	}
	if targetShots <= 0 {
		targetShots = len(units)
	}

	// 句子数不足目标镜头数时，不断把最长的句子按逗号一分为二
	for len(units) < targetShots {
		longest := -1
		longestLen := 0
		for i, u := range units {
			l := utf8.RuneCountInString(u)
			if l > longestLen {
				if _, _, ok := splitUnitInHalf(u); ok {
					longest = i
					longestLen = l
				}
			}
		}
		if longest < 0 || longestLen < 16 {
			break
		}
		left, right, ok := splitUnitInHalf(units[longest])
		if !ok {
			break
		}
		next := make([]string, 0, len(units)+1)
		next = append(next, units[:longest]...)
		next = append(next, left, right)
		next = append(next, units[longest+1:]...)
		units = next
	}

	k := targetShots
	if k > len(units) {
		k = len(units)
	}
	groups := partitionClauses(units, k)
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		text := cleanNarration(strings.Join(g, ""))
		if text != "" {
			out = append(out, text)
		}
	}
	return out
}

// cleanNarration 清理旁白首尾的引号/空白，但保留句末标点
func cleanNarration(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "　 ")
	s = strings.Trim(s, "\"“”")
	// 去掉行内换行
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.TrimSpace(s)
	// 保证以中文标点或普通字符结尾，去掉孤立的前导逗号
	s = strings.TrimLeft(s, "，,、；;：: ")
	return s
}

// isEnglishPrompt 判断生成结果是否为纯英文提示词（不含汉字，且字母数量足够）
func isEnglishPrompt(s string) bool {
	letters, han := 0, 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			han++
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			letters++
		}
	}
	return han == 0 && letters >= 80
}

// cleanModelText 清理模型输出中常见的多余前后缀
func cleanModelText(s string) string {
	s = strings.TrimSpace(s)
	// 模型偶尔会在开头输出一个孤立的 "A" 行
	if strings.HasPrefix(s, "A\n") || strings.HasPrefix(s, "A \n") {
		if idx := strings.Index(s, "\n"); idx >= 0 {
			rest := strings.TrimSpace(s[idx+1:])
			if rest != "" {
				s = rest
			}
		}
	}
	// 去掉可能的 "Prompt:" / "提示词：" 前缀
	for _, prefix := range []string{"Prompt:", "prompt:", "Image prompt:", "英文提示词：", "提示词：", "绘图提示词："} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	// 去掉包裹的引号
	s = strings.Trim(s, "\"“”")
	s = strings.Join(strings.Fields(s), " ")
	return s
}

// buildStylePrefix 根据风格提示词与正文确定全片统一的英文画风前缀（确定性生成，保证跨镜头一致）
func buildStylePrefix(styleHint, content string) string {
	hint := styleHint
	// 注意：不要在前缀/后缀里写 "9:16 vertical composition"、"single frame"、"no collage" 等词，
	// 实测 Ming-Image（cfg=1 无负向词）会把否定词当正向概念，反而画出三格拼图；画幅靠尺寸参数与中文后缀控制。
	base := "cinematic film still, photorealistic, soft film grain"
	palette := "moody low-key lighting, deep shadows"
	hasAny := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(hint, w) {
				return true
			}
		}
		return false
	}
	switch {
	case hasAny("古风", "古代", "仙侠", "武侠", "宫廷"):
		palette = "ancient Chinese setting, warm lantern light, muted ink-wash palette, soft haze"
	case hasAny("温暖", "治愈", "温馨", "日常"):
		palette = "warm golden hour light, soft pastel palette, gentle glow"
	case hasAny("科幻", "赛博", "未来"):
		palette = "cool cyan and magenta neon palette, cinematic sci-fi lighting, reflective surfaces"
	case hasAny("悬疑", "惊悚", "恐怖", "诡异", "阴郁", "压抑"):
		palette = "muted teal and amber palette, moody low-key lighting, deep shadows"
	}
	prefix := base + ", " + palette
	switch detectProtagonistGender(content) {
	case "male":
		prefix += ", a young Chinese male protagonist with short black hair"
	case "female":
		prefix += ", a young Chinese female protagonist with long black hair"
	}
	return prefix
}

// detectProtagonistGender 通过人称代词频次粗略判断主角性别，用于让全片人物外观保持一致
func detectProtagonistGender(content string) string {
	male := strings.Count(content, "他") - strings.Count(content, "他们")
	female := strings.Count(content, "她") - strings.Count(content, "她们")
	if male <= 0 && female <= 0 {
		return ""
	}
	if male >= female*2 && male >= 3 {
		return "male"
	}
	if female >= male*2 && female >= 3 {
		return "female"
	}
	return ""
}

// generateImagePrompt 调用 LM Studio 为单个镜头生成英文绘图提示词
func (r *Runner) generateImagePrompt(ctx context.Context, narration, prevContext, stylePrefix, gender string) (string, error) {
	ctxLine := ""
	if prevContext != "" {
		ctxLine = "前情（仅帮助理解人物与场景，不要画前情）：" + prevContext + "\n"
	}
	if gender == "male" {
		ctxLine += "主角性别：男性（全片保持一致，不要画成女性）\n"
	} else if gender == "female" {
		ctxLine += "主角性别：女性（全片保持一致，不要画成男性）\n"
	}
	prompt := fmt.Sprintf(imagePromptTmpl, stylePrefix, ctxLine, narration)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		raw, err := r.lm.Chat(ctx, "", prompt)
		if err != nil {
			lastErr = err
			r.logger.Warn("生成 image_prompt 失败，准备重试", zap.Int("attempt", attempt), zap.Error(err))
			continue
		}
		text := cleanModelText(raw)
		if err := validateImagePrompt(text, stylePrefix); err == nil {
			return text, nil
		} else {
			lastErr = err
		}
		r.logger.Warn("image_prompt 结果不合格，准备重试",
			zap.Int("attempt", attempt), zap.Error(lastErr), zap.String("raw_preview", preview(raw, 160)))
	}
	return "", fmt.Errorf("生成绘图提示词失败（已重试 3 次）: %w", lastErr)
}

// validateImagePrompt 校验生成的提示词是否合格：纯英文、足够长、没有复述风格前缀/标题
func validateImagePrompt(text, stylePrefix string) error {
	if !isEnglishPrompt(text) {
		return fmt.Errorf("模型输出不是合格的英文提示词")
	}
	if utf8.RuneCountInString(text) < 180 {
		return fmt.Errorf("提示词过短（%d 字符）", utf8.RuneCountInString(text))
	}
	lower := strings.ToLower(text)
	sp := strings.ToLower(stylePrefix)
	if len(sp) > 30 && strings.Contains(lower, sp[:30]) {
		return fmt.Errorf("提示词复述了画风前缀，而不是描述镜头画面")
	}
	for _, bad := range []string{"style defines", "visual style of the short film", "style prefix"} {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("提示词包含元描述（%s）", bad)
		}
	}
	// 禁止拼图/多格/分屏与多个镜头视角（sd-server 容易把多镜头提示词画成三连图）
	for _, bad := range []string{"collage", "split screen", "split-screen", "multiple panels", "storyboard", "comic strip", "triptych", "three panels", "grid of"} {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("提示词包含多格/拼图描述（%s）", bad)
		}
	}
	if shotTypes := countShotTypes(lower); shotTypes > 1 {
		return fmt.Errorf("提示词包含多个镜头视角（%d 种），只允许描述单一镜头", shotTypes)
	}
	return nil
}

// countShotTypes 统计提示词中出现的镜头视角种类数
func countShotTypes(lower string) int {
	types := []string{"wide shot", "close-up", "close up", "low angle", "high angle", "medium shot", "full shot", "over-the-shoulder", "extreme close", "establishing shot", "bird's-eye", "aerial shot"}
	n := 0
	for _, t := range types {
		if strings.Contains(lower, t) {
			n++
		}
	}
	return n
}

// normalizeStoryboard 规范化分镜结果
func normalizeStoryboard(sb *Storyboard) {
	sb.StylePrefix = strings.TrimSpace(sb.StylePrefix)
	clean := make([]Shot, 0, len(sb.Shots))
	for _, s := range sb.Shots {
		s.Narration = strings.TrimSpace(s.Narration)
		s.ImagePrompt = strings.TrimSpace(s.ImagePrompt)
		s.Negative = strings.TrimSpace(s.Negative)
		s.Emotion = strings.TrimSpace(s.Emotion)
		if s.Narration == "" && s.ImagePrompt == "" {
			continue
		}
		if s.Narration == "" {
			s.Narration = s.ImagePrompt
		}
		if s.ImagePrompt == "" {
			s.ImagePrompt = s.Narration
		}
		if s.Negative == "" {
			s.Negative = negativePromptDefault
		}
		s.ID = len(clean) + 1
		clean = append(clean, s)
	}
	sb.Shots = clean
}

// unused 占位确保 lmstudio 导入在 Chat 调用中使用
var _ = lmstudio.Message{}

func preview(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "..."
}
