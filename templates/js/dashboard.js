// 仪表板：服务状态、关键统计、最近任务

let dashboardRefreshTimer = null;

function initDashboard() {
    refreshDashboard();
    // 仪表板可见时每 30 秒刷新一次服务状态
    if (dashboardRefreshTimer) clearInterval(dashboardRefreshTimer);
    dashboardRefreshTimer = setInterval(function () {
        const dash = document.getElementById('dashboard');
        if (dash && !dash.classList.contains('hidden')) {
            refreshPipelineHealth();
            loadDashboardStats();
        }
    }, 30000);
}

function refreshDashboard() {
    refreshPipelineHealth();
    loadDashboardStats();
    if (typeof loadPipelineJobs === 'function') loadPipelineJobs();
}

function renderDashboardHealth(data) {
    const box = document.getElementById('dashServices');
    if (!box) return;
    const services = (data && data.services) || [];
    let html = '';
    services.forEach(function (s) {
        const ok = !!s.ok;
        const optional = s.id === 'ffmpeg';
        const border = ok ? 'border-green-500 border-opacity-50' : (optional ? 'border-yellow-500 border-opacity-50' : 'border-red-500 border-opacity-50');
        const icon = ok ? 'fa-circle-check text-green-400' : (optional ? 'fa-circle-minus text-yellow-300' : 'fa-circle-xmark text-red-400');
        const statusText = ok ? ('可用 ' + (s.latency_ms || 0) + 'ms') : (optional ? '未安装（可选）' : '不可用');
        const statusColor = ok ? 'text-green-300' : (optional ? 'text-yellow-200' : 'text-red-300');
        html += '<div class="border ' + border + ' rounded-xl p-4 glass-effect">' +
            '<div class="flex items-center justify-between gap-2">' +
            '<div class="text-sm font-semibold text-gray-100"><i class="fa-solid ' + icon + ' mr-2"></i>' + escapeHtml(s.name) + '</div>' +
            '<div class="text-xs ' + statusColor + '">' + statusText + '</div>' +
            '</div>' +
            '<div class="text-xs text-gray-300 mt-2 break-words">' + escapeHtml(s.detail || '') + '</div>' +
            (!ok && s.hint ? '<div class="text-xs ' + (optional ? 'text-gray-400' : 'text-yellow-200') + ' mt-2 break-words"><i class="fa-regular fa-lightbulb mr-1"></i>' + escapeHtml(s.hint) + '</div>' : '') +
            '</div>';
    });
    if (data && data.reference_audio) {
        const ref = data.reference_audio;
        html += '<div class="border ' + (ref.ok ? 'border-green-500 border-opacity-50' : 'border-red-500 border-opacity-50') + ' rounded-xl p-4 glass-effect">' +
            '<div class="flex items-center justify-between gap-2">' +
            '<div class="text-sm font-semibold text-gray-100"><i class="fa-solid ' + (ref.ok ? 'fa-circle-check text-green-400' : 'fa-circle-xmark text-red-400') + ' mr-2"></i>参考音频（音色克隆）</div>' +
            '<div class="text-xs ' + (ref.ok ? 'text-green-300' : 'text-red-300') + '">' + (ref.ok ? '存在' : '缺失') + '</div></div>' +
            '<div class="text-xs text-gray-300 mt-2 break-all">' + escapeHtml(ref.path || '') + '</div>' +
            '</div>';
    }
    box.innerHTML = html;
    const timeEl = document.getElementById('dashHealthTime');
    if (timeEl && data && data.checked_at) {
        timeEl.textContent = '最后检查 ' + data.checked_at;
    }
}

async function loadDashboardStats() {
    const chaptersEl = document.getElementById('dashStatChapters');
    const recordsEl = document.getElementById('dashStatRecords');
    const jobsEl = document.getElementById('dashStatJobs');
    const currentEl = document.getElementById('dashCurrentJob');

    try {
        const [chaptersData, recordsData, jobsData] = await Promise.all([
            apiGetJSON('/api/pipeline/chapters'),
            apiGetJSON('/api/pipeline/records'),
            apiGetJSON('/api/pipeline/jobs')
        ]);

        const chapters = chaptersData.chapters || [];
        if (chaptersEl) chaptersEl.textContent = String(chapters.length);

        const projects = recordsData.projects || [];
        let chapterCount = 0;
        let sceneCount = 0;
        let completedCount = 0;
        projects.forEach(function (p) {
            (p.chapters || []).forEach(function (c) {
                chapterCount++;
                sceneCount += c.scene_count || 0;
                completedCount += c.completed || 0;
            });
        });
        if (recordsEl) {
            recordsEl.textContent = projects.length + ' 项目 / ' + chapterCount + ' 章节';
        }
        const recordsSub = document.getElementById('dashStatRecordsSub');
        if (recordsSub) {
            recordsSub.textContent = sceneCount > 0
                ? sceneCount + ' 个镜头，已完成 ' + completedCount + ' 个'
                : '运行新工作流 S6 后写入';
        }

        const jobs = jobsData.jobs || [];
        const running = jobs.filter(function (j) { return j.status === 'running'; });
        if (jobsEl) jobsEl.textContent = String(running.length);
        if (currentEl) {
            if (running.length > 0) {
                const j = running[0];
                currentEl.innerHTML = '<div class="flex flex-wrap items-center justify-between gap-2 text-xs">' +
                    '<span class="text-yellow-200"><i class="fa-solid fa-spinner fa-spin mr-2"></i>正在运行：' + escapeHtml(j.chapter_path || j.output_dir || j.id) + '</span>' +
                    '<button onclick="viewPipelineJob(\'' + escapeHtml(jsStringEscape(j.id)) + '\')" class="text-blue-300 hover:text-blue-100">查看进度 <i class="fa-solid fa-arrow-right ml-1"></i></button>' +
                    '</div>';
            } else {
                currentEl.innerHTML = '<div class="text-xs text-gray-400"><i class="fa-regular fa-circle-check mr-2 text-green-400"></i>当前没有运行中的任务，可在「新工作流」页启动。</div>';
            }
        }
    } catch (e) {
        if (recordsEl) recordsEl.textContent = '—';
        console.error('加载仪表板统计失败', e);
    }
}

function renderDashboardJobs(jobs) {
    const box = document.getElementById('dashRecentJobs');
    if (!box) return;
    if (!jobs || jobs.length === 0) {
        box.innerHTML = '<div class="text-xs text-gray-400">暂无任务记录</div>';
        return;
    }
    let html = '';
    jobs.slice(0, 5).forEach(function (job) { html += pipelineJobRow(job); });
    box.innerHTML = html;
}
