// 通用功能：Tab 切换、全局 WebSocket 日志、工具函数

// ---------- 工具函数 ----------
function escapeHtml(text) {
    return String(text == null ? '' : text)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

async function apiGetJSON(url) {
    const resp = await fetch(url);
    const data = await resp.json().catch(function () { return {}; });
    if (!resp.ok) {
        throw new Error(data.error || ('HTTP ' + resp.status));
    }
    return data;
}

function copyText(text, btn) {
    if (!text) return;
    const done = function () {
        if (!btn) return;
        const old = btn.innerHTML;
        btn.innerHTML = '<i class="fas fa-check mr-1"></i>已复制';
        setTimeout(function () { btn.innerHTML = old; }, 1500);
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done).catch(function () { fallbackCopy(text); done(); });
    } else {
        fallbackCopy(text);
        done();
    }
}

function fallbackCopy(text) {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); } catch (e) { /* ignore */ }
    document.body.removeChild(ta);
}

// 把绝对路径（output/...）转成浏览器可访问的 /files/output/... 地址
function outputPathToURL(absPath) {
    if (!absPath) return '';
    const marker = '/output/';
    const idx = absPath.replace(/\\/g, '/').indexOf(marker);
    if (idx < 0) return '';
    const rel = absPath.replace(/\\/g, '/').substring(idx + marker.length);
    return '/files/output/' + rel.split('/').map(encodeURIComponent).join('/');
}

// ---------- 模态框 ----------
function closeModal() {
    const overlay = document.getElementById('modalOverlay');
    if (overlay) overlay.remove();
}

// ---------- Tab 切换 ----------
function switchTab(tabName, el) {
    document.querySelectorAll('.tab-content').forEach(function (t) {
        t.classList.add('hidden');
        t.classList.remove('active');
    });
    document.querySelectorAll('.nav-tab').forEach(function (b) {
        b.classList.remove('active');
    });
    const selected = document.getElementById(tabName);
    if (selected) {
        selected.classList.remove('hidden');
        selected.classList.add('active');
    }
    if (!el) {
        el = document.querySelector('.nav-tab[data-tab="' + tabName + '"]');
    }
    if (el) el.classList.add('active');
    try { localStorage.setItem('active_tab', tabName); } catch (e) { /* ignore */ }
    try {
        if (window.history && history.replaceState) history.replaceState(null, '', '#' + tabName);
    } catch (e) { /* ignore */ }
    window.scrollTo(0, 0);

    // 进入对应页签时按需加载数据
    if (tabName === 'dashboard' && typeof refreshDashboard === 'function') refreshDashboard();
    else if (tabName === 'pipeline' && typeof onPipelineTabShown === 'function') onPipelineTabShown();
    else if (tabName === 'records' && typeof loadRecords === 'function') loadRecords();
    else if (tabName === 'filemanager' && typeof loadFileManager === 'function') loadFileManager();
    else if (tabName === 'settings' && typeof loadSystemConfig === 'function') loadSystemConfig();
}

// ---------- 全局 WebSocket 日志 ----------
let socket = null;

function initWebSocket() {
    try {
        const proto = window.location.protocol === 'https:' ? 'wss://' : 'ws://';
        socket = new WebSocket(proto + window.location.host + '/ws');
        socket.onopen = function () { console.log('WebSocket connected'); };
        socket.onmessage = function (event) {
            let logData;
            try { logData = JSON.parse(event.data); } catch (e) { return; }
            const tool = String(logData.toolName || '');
            // 新工作流任务在「新工作流」页有独立日志，这里不再重复刷屏
            if (tool.indexOf('pipeline') === 0) return;
            appendGlobalConsole(logData);
        };
        socket.onclose = function () {
            setTimeout(initWebSocket, 5000);
        };
    } catch (e) {
        console.error('Failed to connect to WebSocket:', e);
    }
}

function appendGlobalConsole(logData) {
    const consoleDiv = document.getElementById('console');
    if (!consoleDiv) return;
    const timestamp = new Date().toLocaleTimeString();
    const lineDiv = document.createElement('div');
    lineDiv.className = 'console-line ' + (logData.type || '');
    const typeClass = logData.type === 'error' ? 'text-red-400'
        : (logData.type === 'success' ? 'text-green-400 font-bold' : 'text-gray-300');
    lineDiv.innerHTML = '<span class="text-gray-400">[' + escapeHtml(timestamp) + ']</span> ' +
        '<span class="text-blue-300">[' + escapeHtml(logData.toolName || '系统') + ']</span> ' +
        '<span class="' + typeClass + '">' + escapeHtml(logData.message || '') + '</span>';
    consoleDiv.appendChild(lineDiv);
    // 最多保留 300 行
    while (consoleDiv.childElementCount > 300) {
        consoleDiv.removeChild(consoleDiv.firstElementChild);
    }
    consoleDiv.scrollTop = consoleDiv.scrollHeight;
}

// ---------- 视频背景 ----------
function setupVideoBackground() {
    const video = document.getElementById('myVideo');
    if (!video) return;
    const videos = ['assets/m1.mp4', 'assets/m2.mp4', 'assets/m3.mp4', 'assets/m4.mp4', 'assets/m5.mp4', 'assets/m6.mp4'];
    let currentIndex = Math.floor(Math.random() * videos.length);
    video.addEventListener('ended', function () {
        const previousIndex = currentIndex;
        do {
            currentIndex = Math.floor(Math.random() * videos.length);
        } while (videos.length > 1 && currentIndex === previousIndex);
        video.src = videos[currentIndex];
        video.load();
        video.play().catch(function () { /* 浏览器可能阻止自动播放 */ });
    });
    video.src = videos[currentIndex];
    video.play().catch(function () { /* ignore */ });
}

// ---------- 右侧二维码卷轴 ----------
function toggleQrDock() {
    const dock = document.getElementById('gfQrDock');
    if (dock) dock.classList.toggle('open');
}

document.addEventListener('DOMContentLoaded', function () {
    initWebSocket();
    setupVideoBackground();
    // 点击二维码挂件外部时收起（移动端点击展开后点空白处关闭）
    document.addEventListener('click', function (e) {
        const dock = document.getElementById('gfQrDock');
        if (dock && dock.classList.contains('open') && !dock.contains(e.target)) {
            dock.classList.remove('open');
        }
    });
});
