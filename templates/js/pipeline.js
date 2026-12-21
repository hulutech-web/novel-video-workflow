// 新工作流（镜头为核心）前端逻辑：
// 启动任务 → WebSocket 触发刷新 + 轮询 manifest，展示阶段卡片、镜头进度（缩略图/音频）、实时日志与结果摘要

let pipelineCurrentJob = null;
let pipelineCurrentOutDir = '';
let pipelinePollTimer = null;
let pipelineWs = null;
let pipelineJobsCache = [];
let pipelineLastData = null;

const PIPELINE_STAGE_META = [
    { id: 'S1_prepare', label: 'S1 准备章节' },
    { id: 'S2_storyboard', label: 'S2 分镜与提示词' },
    { id: 'S3_tts', label: 'S3 IndexTTS 配音' },
    { id: 'S4_images', label: 'S4 Ming-Image 生图' },
    { id: 'S5_subtitles', label: 'S5 字幕与时间轴' },
    { id: 'S6_database', label: 'S6 记录数据库' },
    { id: 'S7_jianying', label: 'S7 剪映草稿' }
];

const PIPELINE_STATUS_ZH = {
    pending: '等待',
    running: '进行中',
    done: '完成',
    failed: '失败',
    skipped: '跳过'
};

const PIPELINE_STATUS_ICON = {
    pending: '<i class="fa-regular fa-circle text-gray-500"></i>',
    running: '<i class="fa-solid fa-spinner fa-spin text-yellow-300"></i>',
    done: '<i class="fa-solid fa-circle-check text-green-400"></i>',
    failed: '<i class="fa-solid fa-circle-xmark text-red-400"></i>',
    skipped: '<i class="fa-solid fa-forward text-gray-400"></i>'
};

function pipelineEscape(s) {
    return escapeHtml(s);
}

function pipelineAssetURL(outDir, relFile) {
    if (!outDir || !relFile) return '';
    const norm = String(outDir).replace(/\\/g, '/');
    const marker = '/output/';
    const idx = norm.indexOf(marker);
    if (idx < 0) return '';
    const relDir = norm.substring(idx + marker.length).replace(/\/+$/, '');
    const parts = (relDir + '/' + String(relFile).replace(/^\/+/, '')).split('/');
    return '/files/output/' + parts.map(encodeURIComponent).join('/');
}

// ---------- 初始化 ----------
function initPipelineUI() {
    loadPipelineChapters();
    refreshPipelineHealth();
    loadPipelineJobs();
    connectPipelineWS();

    // 恢复上次查看/运行的任务
    const savedJob = localStorage.getItem('pipeline_job_id');
    const savedOut = localStorage.getItem('pipeline_out_dir');
    if (savedJob) pipelineCurrentJob = savedJob;
    if (savedOut) pipelineCurrentOutDir = savedOut;
    if (pipelineCurrentJob || pipelineCurrentOutDir) {
        pollPipelineStatus();
    } else {
        // 展示 7 个阶段的初始（等待）状态
        renderPipeline({});
    }
}

function onPipelineTabShown() {
    loadPipelineChapters();
    refreshPipelineHealth();
    loadPipelineJobs();
    if (pipelineCurrentJob || pipelineCurrentOutDir) {
        pollPipelineStatus();
    }
}

function connectPipelineWS() {
    try {
        const proto = window.location.protocol === 'https:' ? 'wss://' : 'ws://';
        pipelineWs = new WebSocket(proto + window.location.host + '/ws');
        pipelineWs.onmessage = function (event) {
            try {
                const data = JSON.parse(event.data);
                if (data && data.toolName && String(data.toolName).indexOf('pipeline') === 0) {
                    pollPipelineStatus();
                }
            } catch (e) { /* ignore */ }
        };
        pipelineWs.onclose = function () {
            setTimeout(connectPipelineWS, 3000);
        };
    } catch (e) {
        console.error('pipeline websocket error', e);
    }
}

// ---------- 服务健康检查 ----------
async function fetchPipelineHealth() {
    return apiGetJSON('/api/pipeline/health');
}

async function refreshPipelineHealth() {
    const box = document.getElementById('pipelineHealth');
    if (box) {
        box.innerHTML = '<span class="text-xs text-gray-300"><i class="fa-solid fa-spinner fa-spin mr-1"></i>检查服务中…</span>';
    }
    try {
        const data = await fetchPipelineHealth();
        renderPipelineHealthCompact(data);
        if (typeof renderDashboardHealth === 'function') renderDashboardHealth(data);
    } catch (e) {
        if (box) {
            box.innerHTML = '<span class="text-xs text-red-300">服务检查失败: ' + pipelineEscape(e.message) + '</span>';
        }
    }
}

function renderPipelineHealthCompact(data) {
    const box = document.getElementById('pipelineHealth');
    if (!box) return;
    const services = (data && data.services) || [];
    let html = '';
    services.forEach(function (s) {
        const optional = s.id === 'ffmpeg';
        const ok = !!s.ok;
        const dot = ok ? 'text-green-400' : (optional ? 'text-yellow-300' : 'text-red-400');
        const icon = ok ? 'fa-circle-check' : (optional ? 'fa-circle-minus' : 'fa-circle-xmark');
        const title = s.name + '：' + (s.detail || '') + (s.hint ? '\n' + s.hint : '');
        html += '<span class="inline-flex items-center gap-1 px-2 py-1 rounded-full bg-black bg-opacity-25 border border-white border-opacity-10 text-xs text-gray-200" title="' + pipelineEscape(title) + '">' +
            '<i class="fa-solid ' + icon + ' ' + dot + '"></i>' +
            '<span>' + pipelineEscape(s.name.replace(/（.*?）/g, '')) + '</span>' +
            (ok && s.latency_ms != null ? '<span class="text-gray-400">' + s.latency_ms + 'ms</span>' : '') +
            '</span>';
    });
    if (data && data.checked_at) {
        html += '<span class="text-xs text-gray-400 ml-1">更新于 ' + pipelineEscape(data.checked_at) + '</span>';
    }
    box.innerHTML = html;
}

// ---------- 章节列表 ----------
async function loadPipelineChapters() {
    const sel = document.getElementById('pipelineChapter');
    if (!sel) return;
    try {
        const data = await apiGetJSON('/api/pipeline/chapters');
        const chapters = data.chapters || [];
        const prev = sel.value;
        sel.innerHTML = '';
        if (chapters.length === 0) {
            const opt = document.createElement('option');
            opt.value = '';
            opt.textContent = '（input 目录下未找到章节，请先上传小说）';
            sel.appendChild(opt);
            return;
        }
        chapters.forEach(function (ch) {
            const opt = document.createElement('option');
            opt.value = ch.path;
            opt.textContent = ch.label + '  (' + ch.path + ')';
            sel.appendChild(opt);
        });
        if (prev) sel.value = prev;
    } catch (e) {
        console.error('加载章节列表失败', e);
    }
}

// ---------- 启动任务 ----------
async function startPipeline() {
    const chapterSel = document.getElementById('pipelineChapter');
    const manual = document.getElementById('pipelineChapterManual');
    let chapterPath = (chapterSel && chapterSel.value) || '';
    if (manual && manual.value.trim() !== '') chapterPath = manual.value.trim();
    if (!chapterPath) {
        alert('请先选择或填写章节路径（例如 input/幽灵客栈/chapter_02）');
        return;
    }
    const outputDir = ((document.getElementById('pipelineOutputDir') || {}).value || '').trim();
    const size = (document.getElementById('pipelineSize') || {}).value || 'draft';
    const shotsVal = (document.getElementById('pipelineShotCount') || {}).value || '';
    const from = (document.getElementById('pipelineFrom') || {}).value || '';
    const to = (document.getElementById('pipelineTo') || {}).value || '';
    const style = ((document.getElementById('pipelineStyle') || {}).value || '').trim();
    const force = !!(document.getElementById('pipelineForce') || {}).checked;
    const skipDB = !!(document.getElementById('pipelineSkipDB') || {}).checked;

    const body = {
        chapter_path: chapterPath,
        output_dir: outputDir,
        size: size,
        shots: shotsVal ? parseInt(shotsVal, 10) : 0,
        from_stage: from,
        to_stage: to,
        style: style,
        force: force,
        skip_database: skipDB
    };
    const btn = document.getElementById('pipelineStartBtn');
    const btnHTML = btn ? btn.innerHTML : '';
    if (btn) {
        btn.disabled = true;
        btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin mr-2"></i>启动中…';
    }
    try {
        const resp = await fetch('/api/pipeline/run', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body)
        });
        const data = await resp.json().catch(function () { return {}; });
        if (!resp.ok) {
            alert(data.error || '启动失败');
            return;
        }
        pipelineCurrentJob = data.job.id;
        pipelineCurrentOutDir = data.job.output_dir || outputDir || '';
        localStorage.setItem('pipeline_job_id', pipelineCurrentJob);
        localStorage.setItem('pipeline_out_dir', pipelineCurrentOutDir);
        const logDiv = document.getElementById('pipelineLog');
        if (logDiv) logDiv.innerHTML = '';
        const resultDiv = document.getElementById('pipelineResult');
        if (resultDiv) resultDiv.innerHTML = '';
        pollPipelineStatus();
        startPipelinePolling();
        loadPipelineJobs();
    } catch (e) {
        alert('请求失败: ' + e);
    } finally {
        if (btn) {
            btn.disabled = false;
            btn.innerHTML = btnHTML;
        }
    }
}

function startPipelinePolling() {
    if (pipelinePollTimer) clearInterval(pipelinePollTimer);
    pipelinePollTimer = setInterval(pollPipelineStatus, 2000);
}

function stopPipelinePolling() {
    if (pipelinePollTimer) {
        clearInterval(pipelinePollTimer);
        pipelinePollTimer = null;
    }
}

async function pollPipelineStatus() {
    if (!pipelineCurrentJob && !pipelineCurrentOutDir) return;
    let url = '/api/pipeline/status?';
    const params = [];
    if (pipelineCurrentJob) params.push('job_id=' + encodeURIComponent(pipelineCurrentJob));
    if (pipelineCurrentOutDir) params.push('out_dir=' + encodeURIComponent(pipelineCurrentOutDir));
    url += params.join('&');
    try {
        const resp = await fetch(url);
        if (!resp.ok) return;
        const data = await resp.json();
        pipelineLastData = data;
        if (!data.job && pipelineCurrentJob) {
            // 服务重启后内存中的任务丢失：退回到按 out_dir 展示 manifest
            pipelineCurrentJob = null;
            localStorage.removeItem('pipeline_job_id');
        }
        if (data.job && data.job.output_dir) {
            pipelineCurrentOutDir = data.job.output_dir;
            localStorage.setItem('pipeline_out_dir', pipelineCurrentOutDir);
        }
        if (data.output_dir) {
            pipelineCurrentOutDir = data.output_dir;
            localStorage.setItem('pipeline_out_dir', pipelineCurrentOutDir);
        }
        renderPipeline(data);
        if (data.job) {
            if (data.job.status === 'done' || data.job.status === 'failed') {
                stopPipelinePolling();
                localStorage.removeItem('pipeline_job_id');
                loadPipelineJobs();
            } else if (!pipelinePollTimer) {
                startPipelinePolling();
            }
        } else {
            stopPipelinePolling();
        }
    } catch (e) { /* ignore transient errors */ }
}

// ---------- 渲染 ----------
function renderPipeline(data) {
    const job = data.job;
    const manifest = data.manifest || {};
    const stagesState = manifest.stages || {};
    const storyboard = data.storyboard || {};
    const shots = storyboard.shots || [];
    const shotStates = manifest.shots || {};

    let ttsDone = 0;
    let imgDone = 0;
    shots.forEach(function (shot) {
        const ss = shotStates[String(shot.id)] || {};
        if (ss.tts && ss.tts.status === 'done') ttsDone++;
        if (ss.image && ss.image.status === 'done') imgDone++;
    });
    const totalShots = shots.length;

    // 顶部状态
    const statusText = document.getElementById('pipelineStatusText');
    if (statusText) {
        if (job) {
            let cls = 'text-blue-300';
            let txt = '运行中…';
            if (job.status === 'done') { cls = 'text-green-400'; txt = '已完成'; }
            if (job.status === 'failed') { cls = 'text-red-400'; txt = '失败: ' + (job.error || ''); }
            const elapsed = job.elapsed_ms ? (job.elapsed_ms / 1000).toFixed(1) + 's' : '';
            statusText.className = 'text-sm font-semibold ' + cls;
            statusText.textContent = txt +
                (job.chapter_path ? '  | 章节: ' + job.chapter_path : '') +
                (job.output_dir ? '  | 输出: ' + job.output_dir : '') +
                (elapsed ? '  | 用时: ' + elapsed : '');
        } else if (pipelineCurrentOutDir) {
            statusText.className = 'text-sm text-gray-200';
            statusText.textContent = '上次输出目录: ' + pipelineCurrentOutDir + '（未找到运行中的任务，显示的是磁盘上的 manifest 状态）';
        } else {
            statusText.textContent = '';
        }
    }

    // 进度条
    let doneStageCount = 0;
    let fractionSum = 0;
    let runningStage = null;
    PIPELINE_STAGE_META.forEach(function (st) {
        const s = stagesState[st.id] || {};
        const status = s.status || 'pending';
        if (status === 'done' || status === 'skipped') {
            doneStageCount++;
            fractionSum += 1;
        } else if (status === 'running') {
            runningStage = st;
            let sub = 0.5;
            if (st.id === 'S3_tts' && totalShots > 0) sub = ttsDone / totalShots;
            if (st.id === 'S4_images' && totalShots > 0) sub = imgDone / totalShots;
            fractionSum += sub;
        }
    });
    let overall = Math.round((fractionSum / PIPELINE_STAGE_META.length) * 100);
    if (job && job.status === 'done') overall = 100;
    const bar = document.getElementById('pipelineProgressBar');
    if (bar) {
        bar.style.width = overall + '%';
        bar.className = 'h-2 rounded-full transition-all duration-500 ' +
            (job && job.status === 'failed' ? 'bg-red-500' : (job && job.status === 'done' ? 'bg-green-500' : 'bg-gradient-to-r from-blue-500 to-indigo-500'));
    }
    const progText = document.getElementById('pipelineProgressText');
    if (progText) {
        let txt = '总进度 ' + overall + '% · 阶段 ' + Math.min(doneStageCount + (runningStage ? 1 : 0), 7) + '/7';
        if (totalShots > 0) {
            txt += ' · 配音 ' + ttsDone + '/' + totalShots + ' · 图片 ' + imgDone + '/' + totalShots;
        }
        if (runningStage) txt += ' · 正在执行 ' + runningStage.label;
        progText.textContent = txt;
    }

    // 阶段卡片
    const stagesDiv = document.getElementById('pipelineStages');
    if (stagesDiv) {
        let html = '';
        PIPELINE_STAGE_META.forEach(function (st) {
            const s = stagesState[st.id] || {};
            const status = s.status || 'pending';
            let border = 'border-gray-600';
            if (status === 'running') border = 'border-yellow-400';
            if (status === 'done') border = 'border-green-500';
            if (status === 'failed') border = 'border-red-500';
            const dur = s.duration_ms ? ' · ' + (s.duration_ms / 1000).toFixed(1) + 's' : '';
            const msg = s.error || s.message || '';
            html += '<div class="border rounded-lg p-3 glass-effect ' + border + '">' +
                '<div class="flex justify-between items-center gap-2">' +
                '<span class="font-semibold text-sm text-gray-100">' + PIPELINE_STATUS_ICON[status] + ' ' + st.label + '</span>' +
                '<span class="text-xs text-gray-300 whitespace-nowrap">' + (PIPELINE_STATUS_ZH[status] || status) + dur + '</span></div>' +
                '<div class="text-xs mt-1 break-words ' + (s.error ? 'text-red-300' : 'text-gray-300') + '">' + pipelineEscape(msg) + '</div>' +
                '</div>';
        });
        stagesDiv.innerHTML = html;
    }

    // 镜头进度
    const shotsDiv = document.getElementById('pipelineShots');
    if (shotsDiv) {
        if (shots.length === 0) {
            shotsDiv.innerHTML = '<div class="text-xs text-gray-400 py-4 text-center">尚无分镜数据（运行 S2 分镜后显示）</div>';
        } else {
            let html = '';
            shots.forEach(function (shot) {
                const ss = shotStates[String(shot.id)] || {};
                const tts = ss.tts || {};
                const img = ss.image || {};
                const ttsDone = tts.status === 'done';
                const imgDone = img.status === 'done';
                const ttsBadge = ttsDone
                    ? '<span class="text-green-400"><i class="fa-solid fa-microphone mr-1"></i>' + (tts.duration_sec ? tts.duration_sec.toFixed(1) + 's' : '✔') + '</span>'
                    : (tts.status === 'failed' ? '<span class="text-red-400"><i class="fa-solid fa-microphone-slash mr-1"></i>失败</span>' : '<span class="text-gray-400"><i class="fa-regular fa-clock mr-1"></i>配音</span>');
                const imgBadge = imgDone
                    ? '<span class="text-green-400"><i class="fa-solid fa-image mr-1"></i>' + pipelineEscape(img.size || '✔') + '</span>'
                    : (img.status === 'failed' ? '<span class="text-red-400"><i class="fa-solid fa-image mr-1"></i>失败</span>' : '<span class="text-gray-400"><i class="fa-regular fa-clock mr-1"></i>生图</span>');

                let thumb = '<div class="w-14 h-24 flex-shrink-0 rounded bg-black bg-opacity-40 border border-white border-opacity-10 flex items-center justify-center text-gray-500"><i class="fa-regular fa-image"></i></div>';
                if (imgDone && img.file) {
                    const imgURL = pipelineAssetURL(pipelineCurrentOutDir, img.file);
                    if (imgURL) {
                        thumb = '<img src="' + imgURL + '?t=' + encodeURIComponent(ss.image.elapsed_ms || '') + '" onclick="pipelinePreviewImage(\'' + imgURL + '\')" class="w-14 h-24 flex-shrink-0 rounded object-cover border border-white border-opacity-20 cursor-pointer" alt="镜头' + shot.id + '">';
                    }
                }
                let audioHTML = '';
                if (ttsDone && tts.file) {
                    const audioURL = pipelineAssetURL(pipelineCurrentOutDir, tts.file);
                    if (audioURL) {
                        audioHTML = '<audio controls preload="none" class="w-full h-8 mt-1" src="' + audioURL + '"></audio>';
                    }
                }
                html += '<div class="border border-gray-600 rounded-lg p-2 text-xs glass-effect flex gap-2">' +
                    thumb +
                    '<div class="flex-grow min-w-0">' +
                    '<div class="flex justify-between items-center gap-2"><span class="text-blue-300 font-semibold">#' + shot.id + '</span>' +
                    '<span class="whitespace-nowrap">' + ttsBadge + ' &nbsp; ' + imgBadge + '</span></div>' +
                    '<div class="text-gray-200 mt-1 line-clamp-2" title="' + pipelineEscape(shot.narration || '') + '">' + pipelineEscape(shot.narration || '') + '</div>' +
                    audioHTML +
                    '</div></div>';
            });
            shotsDiv.innerHTML = html;
        }
    }

    // 实时日志
    const logDiv = document.getElementById('pipelineLog');
    if (logDiv && job && job.logs) {
        let html = '';
        job.logs.forEach(function (l) {
            const color = l.status === 'failed' ? 'text-red-400' : (l.status === 'done' ? 'text-green-400' : (l.status === 'skip' ? 'text-gray-400' : 'text-gray-200'));
            html += '<div><span class="text-gray-500">[' + pipelineEscape(l.time) + ']</span> ' +
                '<span class="text-blue-300">[' + pipelineEscape(l.stage) + ']</span> ' +
                '<span class="' + color + '">' + pipelineEscape(l.message) + '</span></div>';
        });
        logDiv.innerHTML = html || '<div class="text-gray-500">暂无日志</div>';
        logDiv.scrollTop = logDiv.scrollHeight;
    } else if (logDiv && !job) {
        logDiv.innerHTML = '<div class="text-gray-500">暂无日志：启动任务后这里会实时显示进度日志。</div>';
    }

    renderPipelineResult(job);
}

function renderPipelineResult(job) {
    const box = document.getElementById('pipelineResult');
    if (!box) return;
    if (!job) {
        box.innerHTML = '';
        return;
    }
    if (job.status === 'failed') {
        box.innerHTML = '<div class="border border-red-500 border-opacity-60 rounded-lg p-4 glass-effect">' +
            '<div class="text-red-300 font-semibold mb-1"><i class="fa-solid fa-circle-xmark mr-2"></i>任务失败</div>' +
            '<div class="text-xs text-gray-200 break-words">' + pipelineEscape(job.error || '未知错误') + '</div>' +
            '<div class="text-xs text-gray-400 mt-2">已完成的阶段/镜头会自动保存，修复问题后从失败阶段重跑即可（选择对应起始阶段，无需强制重做）。</div>' +
            '</div>';
        return;
    }
    if (job.status !== 'done') {
        box.innerHTML = '';
        return;
    }
    const res = job.result || {};
    const outDir = res.output_dir || job.output_dir || '';
    let html = '<div class="border border-green-500 border-opacity-60 rounded-lg p-4 glass-effect">' +
        '<div class="text-green-400 font-semibold mb-2"><i class="fa-solid fa-circle-check mr-2"></i>流水线完成' +
        (job.elapsed_ms ? '（用时 ' + (job.elapsed_ms / 1000).toFixed(1) + 's）' : '') + '</div>';
    if (outDir) {
        html += '<div class="flex flex-wrap items-center gap-2 text-xs text-gray-200 mb-1">' +
            '<span class="text-gray-400">输出目录:</span><code class="break-all">' + pipelineEscape(outDir) + '</code>' +
            '<button onclick="copyText(\'' + pipelineEscape(jsStringEscape(outDir)) + '\', this)" class="text-blue-300 hover:text-blue-100"><i class="fa-regular fa-copy mr-1"></i>复制</button></div>';
    }
    if (res.jianying_installed_dir) {
        html += '<div class="flex flex-wrap items-center gap-2 text-xs text-gray-200 mb-1">' +
            '<span class="text-gray-400">已安装剪映草稿:</span><code class="break-all">' + pipelineEscape(res.jianying_installed_dir) + '</code>' +
            '<button onclick="copyText(\'' + pipelineEscape(jsStringEscape(res.jianying_installed_dir)) + '\', this)" class="text-blue-300 hover:text-blue-100"><i class="fa-regular fa-copy mr-1"></i>复制</button></div>';
    } else if (res.jianying_project_dir) {
        html += '<div class="text-xs text-yellow-200 mb-1">便携草稿: <code class="break-all">' + pipelineEscape(res.jianying_project_dir) + '</code>（未自动安装到剪映，可点击下方「重新导入剪映」）</div>';
    }
    if (res.db_scene_count) {
        html += '<div class="text-xs text-gray-200 mb-1"><span class="text-gray-400">数据库记录:</span> 项目 #' + res.db_project_id + ' / 章节 #' + res.db_chapter_id + ' / ' + res.db_scene_count + ' 个场景</div>';
    }
    html += '<div class="flex flex-wrap gap-2 mt-3">';
    if (outDir) {
        html += '<button onclick="reimportJianying(\'' + pipelineEscape(jsStringEscape(outDir)) + '\', this)" class="bg-gradient-to-r from-green-500 to-emerald-600 hover:from-green-600 hover:to-emerald-700 text-white px-3 py-1.5 rounded text-xs"><i class="fa-solid fa-share mr-1"></i>重新导入剪映草稿</button>';
    }
    html += '<button onclick="switchTab(\'records\')" class="bg-white bg-opacity-10 hover:bg-opacity-20 text-gray-100 px-3 py-1.5 rounded text-xs"><i class="fa-solid fa-database mr-1"></i>查看成片记录</button>';
    html += '<span class="text-xs text-gray-400 self-center">提示：导入剪映前请先关闭剪映，否则可能被剪映回写覆盖。</span>';
    html += '</div></div>';
    box.innerHTML = html;
}

function jsStringEscape(s) {
    return String(s == null ? '' : s).replace(/\\/g, '\\\\').replace(/'/g, "\\'").replace(/\n/g, '\\n');
}

async function reimportJianying(outDir, btn) {
    if (!outDir) return;
    const old = btn ? btn.innerHTML : '';
    if (btn) {
        btn.disabled = true;
        btn.innerHTML = '<i class="fa-solid fa-spinner fa-spin mr-1"></i>导入中…';
    }
    try {
        const resp = await fetch('/api/pipeline/jianying', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ out_dir: outDir })
        });
        const data = await resp.json().catch(function () { return {}; });
        if (!resp.ok) {
            alert('重新导入剪映失败: ' + (data.error || ('HTTP ' + resp.status)));
        } else {
            const r = data.result || {};
            alert('已重新生成并安装剪映草稿' + (r.installed_dir ? '：\n' + r.installed_dir : '') + '\n\n如果剪映已打开，请先完全退出再重新打开。');
        }
    } catch (e) {
        alert('请求失败: ' + e);
    } finally {
        if (btn) {
            btn.disabled = false;
            btn.innerHTML = old;
        }
    }
}

function pipelinePreviewImage(url) {
    const overlay = document.createElement('div');
    overlay.className = 'fixed inset-0 bg-black bg-opacity-90 flex items-center justify-center z-50 p-4';
    overlay.id = 'modalOverlay';
    overlay.onclick = closeModal;
    overlay.innerHTML = '<img src="' + url + '" class="max-h-[90vh] max-w-full object-contain rounded-xl">';
    document.body.appendChild(overlay);
}

// ---------- 最近任务 ----------
async function loadPipelineJobs() {
    try {
        const data = await apiGetJSON('/api/pipeline/jobs');
        pipelineJobsCache = data.jobs || [];
        renderPipelineHistory(pipelineJobsCache);
        if (typeof renderDashboardJobs === 'function') renderDashboardJobs(pipelineJobsCache);
    } catch (e) { /* ignore */ }
}

function pipelineJobStatusBadge(status) {
    if (status === 'done') return '<span class="text-green-400">完成</span>';
    if (status === 'failed') return '<span class="text-red-400">失败</span>';
    if (status === 'running') return '<span class="text-yellow-300"><i class="fa-solid fa-spinner fa-spin mr-1"></i>运行中</span>';
    return '<span class="text-gray-400">' + pipelineEscape(status) + '</span>';
}

function pipelineJobRow(job) {
    const outDir = job.output_dir || '';
    const label = job.chapter_path || job.chapter || outDir || '(未命名)';
    const started = (job.started_at || '').replace('T', ' ').slice(0, 19);
    const elapsed = job.elapsed_ms ? (job.elapsed_ms / 1000).toFixed(1) + 's' : '';
    return '<div class="flex flex-wrap items-center justify-between gap-2 border border-white border-opacity-10 rounded-lg px-3 py-2 bg-black bg-opacity-20 text-xs">' +
        '<div class="min-w-0">' +
        '<div class="text-gray-100 font-medium truncate">' + pipelineEscape(label) + '</div>' +
        '<div class="text-gray-400">' + pipelineEscape(started) + (elapsed ? ' · ' + elapsed : '') + '</div>' +
        '</div>' +
        '<div class="flex items-center gap-3">' + pipelineJobStatusBadge(job.status) +
        '<button onclick="viewPipelineJob(\'' + pipelineEscape(jsStringEscape(job.id)) + '\')" class="text-blue-300 hover:text-blue-100"><i class="fa-regular fa-eye mr-1"></i>查看</button>' +
        '</div></div>';
}

function renderPipelineHistory(jobs) {
    const box = document.getElementById('pipelineHistory');
    if (!box) return;
    if (!jobs || jobs.length === 0) {
        box.innerHTML = '<div class="text-xs text-gray-400">暂无任务记录（服务重启后内存中的历史任务会清空，磁盘上的 manifest 仍可继续续跑）</div>';
        return;
    }
    let html = '';
    jobs.slice(0, 10).forEach(function (job) { html += pipelineJobRow(job); });
    box.innerHTML = html;
}

function viewPipelineJob(jobId) {
    const job = (pipelineJobsCache || []).filter(function (j) { return j.id === jobId; })[0];
    if (!job) return;
    pipelineCurrentJob = job.id;
    pipelineCurrentOutDir = job.output_dir || '';
    localStorage.setItem('pipeline_job_id', pipelineCurrentJob);
    if (pipelineCurrentOutDir) localStorage.setItem('pipeline_out_dir', pipelineCurrentOutDir);
    switchTab('pipeline');
    pollPipelineStatus();
    if (job.status === 'running') {
        startPipelinePolling();
    } else {
        stopPipelinePolling();
    }
}
