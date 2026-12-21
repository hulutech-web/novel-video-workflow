// 系统设置：只读展示当前生效的 config.yaml 配置（新工作流）
// 修改配置请直接编辑 config.yaml，重新运行任务时会重新加载，无需重启 Web 服务。

function settingsKV(label, value, mono) {
    const val = (value === undefined || value === null || value === '') ? '—' : String(value);
    return '<div class="flex justify-between gap-3 py-1.5 border-b border-white border-opacity-10 last:border-0">' +
        '<span class="text-xs text-gray-400 whitespace-nowrap">' + escapeHtml(label) + '</span>' +
        '<span class="text-xs text-gray-100 text-right break-all ' + (mono ? 'font-mono' : '') + '">' + escapeHtml(val) + '</span>' +
        '</div>';
}

function settingsCard(title, icon, bodyHTML) {
    return '<div class="glass-effect rounded-xl p-4 border border-white border-opacity-10">' +
        '<h3 class="text-sm font-semibold text-white mb-2 flex items-center"><i class="fa-solid ' + icon + ' mr-2 text-blue-300"></i>' + escapeHtml(title) + '</h3>' +
        bodyHTML + '</div>';
}

async function loadSystemConfig() {
    const box = document.getElementById('settingsConfig');
    if (!box) return;
    box.innerHTML = '<div class="text-sm text-gray-300 py-8 text-center"><i class="fa-solid fa-spinner fa-spin mr-2"></i>加载配置…</div>';
    try {
        const cfg = await apiGetJSON('/api/pipeline/config');
        renderSystemConfig(cfg);
    } catch (e) {
        box.innerHTML = '<div class="text-sm text-red-300 py-8 text-center">加载配置失败: ' + escapeHtml(e.message) + '</div>';
    }
}

function renderSystemConfig(cfg) {
    const box = document.getElementById('settingsConfig');
    if (!box) return;
    const svc = cfg.services || {};
    const lm = svc.lmstudio || {};
    const img = svc.mingimage || {};
    const tts = svc.indextts || {};
    const pl = cfg.pipeline || {};
    const db = cfg.database || {};

    let html = '';

    if (cfg.load_error) {
        html += '<div class="mb-4 border border-red-500 border-opacity-60 rounded-xl p-3 text-xs text-red-300 glass-effect">' +
            '<i class="fa-solid fa-triangle-exclamation mr-2"></i>读取 config.yaml 失败，当前显示的是内置默认配置：' + escapeHtml(cfg.load_error) + '</div>';
    }

    html += '<div class="mb-4 glass-effect rounded-xl p-4 border border-white border-opacity-10 text-xs text-gray-300">' +
        '<div class="flex flex-wrap items-center gap-x-4 gap-y-1">' +
        '<span><i class="fa-solid fa-file-code mr-1 text-blue-300"></i>配置文件：<code class="font-mono break-all">' + escapeHtml(cfg.config_file || '未找到 config.yaml（使用默认配置）') + '</code></span>' +
        '<span><i class="fa-solid fa-database mr-1 text-blue-300"></i>数据库：<code class="font-mono">' + escapeHtml(db.path || './db.sqlite') + '</code></span>' +
        '<button onclick="loadSystemConfig()" class="ml-auto text-blue-300 hover:text-blue-100"><i class="fa-solid fa-rotate mr-1"></i>重新读取</button>' +
        '</div>' +
        '<div class="text-gray-400 mt-2"><i class="fa-regular fa-lightbulb mr-1 text-yellow-200"></i>修改 config.yaml 后重新运行任务即可生效（每次运行都会重新加载配置），无需重启 Web 服务。</div>' +
        '</div>';

    html += '<div class="grid grid-cols-1 lg:grid-cols-3 gap-4 mb-4">';
    html += settingsCard('LM Studio（分镜 / 提示词）', 'fa-robot',
        settingsKV('接口地址', lm.base_url, true) +
        settingsKV('模型', lm.model, true) +
        settingsKV('温度', lm.temperature) +
        settingsKV('max_tokens', lm.max_tokens) +
        settingsKV('超时', (lm.timeout_seconds || 0) + 's'));
    html += settingsCard('Ming-Image sd-server（生图）', 'fa-image',
        settingsKV('接口地址', img.base_url, true) +
        settingsKV('调用模式', img.mode) +
        settingsKV('草稿尺寸 draft', img.draft_size, true) +
        settingsKV('成品尺寸 final', img.final_size, true) +
        settingsKV('步数 steps', img.steps) +
        settingsKV('flow_shift', img.flow_shift) +
        settingsKV('cfg_scale', img.cfg_scale) +
        settingsKV('采样器', (img.sampler || '') + ' / ' + (img.scheduler || '')) +
        settingsKV('提示词后缀', img.prompt_suffix));
    html += settingsCard('IndexTTS 2.5（配音 CLI）', 'fa-microphone',
        settingsKV('项目目录', tts.project_dir, true) +
        settingsKV('批量脚本', tts.script_path || 'scripts/index_tts/batch_synth_v25.py', true) +
        settingsKV('uv 命令', tts.uv_bin, true) +
        settingsKV('模型目录', tts.model_dir, true) +
        settingsKV('语言', tts.lang) +
        settingsKV('超时', (tts.timeout_seconds || 0) + 's'));
    html += '</div>';

    html += '<div class="grid grid-cols-1 lg:grid-cols-2 gap-4">';
    html += settingsCard('分镜与流水线参数', 'fa-sliders',
        settingsKV('输出目录', pl.output_dir, true) +
        settingsKV('参考音频', pl.reference_audio, true) +
        settingsKV('分镜密度（镜/100字）', pl.images_per_100_chars) +
        settingsKV('镜头数范围', (pl.min_shots || 0) + ' ~ ' + (pl.max_shots || 0)) +
        settingsKV('单块最大字数', pl.max_chars_per_chunk) +
        settingsKV('镜头间隔静音', (pl.silence_ms || 0) + ' ms') +
        settingsKV('seed 起始值', pl.seed_base) +
        settingsKV('每行字幕最大字数', pl.max_subtitle_chars_per_line));
    html += settingsCard('画风提示（style_hint）', 'fa-palette',
        '<div class="text-xs text-gray-200 leading-relaxed break-words">' + escapeHtml(pl.style_hint || '—') + '</div>' +
        '<div class="text-xs text-gray-400 mt-2">该提示词用于生成英文画风前缀（统一色调、人物一致性）。单次任务可在「新工作流」页的「风格提示」里覆盖。</div>' +
        '<div class="text-xs text-gray-400 mt-1">生图尺寸：draft = ' + escapeHtml(img.draft_size || '') + '（快），final = ' + escapeHtml(img.final_size || '') + '（清晰但慢约一倍）。</div>');
    html += '</div>';

    box.innerHTML = html;
}
