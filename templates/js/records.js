// 成片记录：展示数据库（S6_database 写入）中的项目 → 章节 → 场景

let recordsCache = null;

async function loadRecords() {
    const box = document.getElementById('recordsList');
    if (!box) return;
    box.innerHTML = '<div class="text-sm text-gray-300 py-8 text-center"><i class="fa-solid fa-spinner fa-spin mr-2"></i>加载成片记录…</div>';
    try {
        const data = await apiGetJSON('/api/pipeline/records');
        recordsCache = data.projects || [];
        renderRecords(recordsCache);
    } catch (e) {
        box.innerHTML = '<div class="text-sm text-red-300 py-8 text-center">加载失败: ' + escapeHtml(e.message) + '</div>';
    }
}

function renderRecords(projects) {
    const box = document.getElementById('recordsList');
    if (!box) return;
    if (!projects || projects.length === 0) {
        box.innerHTML = '<div class="text-center py-12 text-gray-300">' +
            '<i class="fa-solid fa-database text-4xl mb-3 opacity-60"></i>' +
            '<p class="text-base">暂无成片记录</p>' +
            '<p class="text-xs text-gray-400 mt-2">运行「新工作流」到 S6 记录数据库阶段后，这里会按项目 / 章节 / 镜头展示记录。</p>' +
            '<button onclick="switchTab(\'pipeline\')" class="mt-4 bg-gradient-to-r from-blue-500 to-indigo-600 hover:from-blue-600 hover:to-indigo-700 text-white px-4 py-2 rounded-lg text-sm"><i class="fa-solid fa-play mr-2"></i>前往新工作流</button>' +
            '</div>';
        return;
    }

    let html = '';
    projects.forEach(function (project, pIdx) {
        const chapters = project.chapters || [];
        html += '<div class="mb-6">' +
            '<div class="flex items-center gap-2 mb-3">' +
            '<i class="fa-solid fa-book-open text-blue-300"></i>' +
            '<h3 class="text-lg font-semibold text-white">' + escapeHtml(project.name) + '</h3>' +
            '<span class="text-xs text-gray-400">项目 #' + project.id + ' · ' + chapters.length + ' 个章节</span>' +
            '</div>';
        if (chapters.length === 0) {
            html += '<div class="text-xs text-gray-400 pl-6">该项目下暂无章节记录</div></div>';
            return;
        }
        chapters.forEach(function (chapter, cIdx) {
            const scenes = chapter.scenes || [];
            const openAttr = (pIdx === 0 && cIdx === 0) ? ' open' : '';
            const completeAll = chapter.scene_count > 0 && chapter.completed === chapter.scene_count;
            html += '<details class="glass-effect rounded-xl border border-white border-opacity-10 mb-3"' + openAttr + '>' +
                '<summary class="cursor-pointer px-4 py-3 flex flex-wrap items-center justify-between gap-2">' +
                '<div class="flex items-center gap-2">' +
                '<i class="fa-solid fa-clapperboard text-indigo-300"></i>' +
                '<span class="text-white font-medium">' + escapeHtml(chapter.title) + '</span>' +
                '<span class="text-xs ' + (completeAll ? 'text-green-300' : 'text-yellow-200') + '">' + chapter.completed + '/' + chapter.scene_count + ' 镜头完成</span>' +
                '</div>' +
                '<div class="flex items-center gap-3 text-xs text-gray-400">' +
                '<span>' + chapter.char_count + ' 字</span>' +
                '<span>更新 ' + escapeHtml(chapter.updated_at) + '</span>' +
                (chapter.out_dir ? '<button onclick="event.preventDefault(); reimportJianying(\'' + escapeHtml(jsStringEscape(chapter.out_dir)) + '\', this)" class="text-green-300 hover:text-green-100" title="根据已有 timeline.json 重新生成并安装剪映草稿"><i class="fa-solid fa-share mr-1"></i>重新导入剪映</button>' : '') +
                '</div>' +
                '</summary>' +
                '<div class="px-4 pb-4">';
            if (scenes.length === 0) {
                html += '<div class="text-xs text-gray-400 py-3">该章节暂无场景记录</div>';
            } else {
                html += '<div class="grid grid-cols-1 md:grid-cols-2 gap-3">';
                scenes.forEach(function (sc) {
                    const statusBadge = sc.status === 'completed'
                        ? '<span class="text-green-400">已完成</span>'
                        : (sc.status === 'processing' ? '<span class="text-yellow-300">处理中</span>' : '<span class="text-gray-400">' + escapeHtml(sc.status || 'pending') + '</span>');
                    let thumb;
                    if (sc.image_url) {
                        thumb = '<img src="' + sc.image_url + '" onclick="recordsPreviewImage(\'' + escapeHtml(jsStringEscape(sc.image_url)) + '\')" class="w-24 h-40 flex-shrink-0 object-cover rounded-lg border border-white border-opacity-20 cursor-pointer" alt="镜头' + sc.index + '">';
                    } else {
                        thumb = '<div class="w-24 h-40 flex-shrink-0 rounded-lg bg-black bg-opacity-40 border border-white border-opacity-10 flex items-center justify-center text-gray-500"><i class="fa-regular fa-image text-2xl"></i></div>';
                    }
                    html += '<div class="border border-white border-opacity-10 rounded-lg p-3 bg-black bg-opacity-20 flex gap-3">' +
                        thumb +
                        '<div class="flex-grow min-w-0">' +
                        '<div class="flex items-center justify-between gap-2">' +
                        '<span class="text-sm text-blue-300 font-semibold">#' + sc.index + ' ' + escapeHtml(sc.title || '') + '</span>' +
                        '<span class="text-xs">' + statusBadge + '</span>' +
                        '</div>' +
                        '<div class="text-xs text-gray-200 mt-1 leading-relaxed">' + escapeHtml(sc.narration || '') + '</div>' +
                        (sc.audio_url ? '<audio controls preload="none" class="w-full h-8 mt-2" src="' + sc.audio_url + '"></audio>' : '') +
                        '<div class="text-[11px] text-gray-400 mt-1 flex flex-wrap gap-x-3 gap-y-0.5">' +
                        (sc.duration_sec ? '<span>时长 ' + sc.duration_sec.toFixed(1) + 's</span>' : '') +
                        (sc.size ? '<span>尺寸 ' + escapeHtml(sc.size) + '</span>' : '') +
                        (sc.seed ? '<span>seed ' + sc.seed + '</span>' : '') +
                        '</div>' +
                        '<details class="mt-2 text-[11px] text-gray-300">' +
                        '<summary class="cursor-pointer text-blue-300">查看提示词</summary>' +
                        '<div class="mt-1 break-words"><span class="text-gray-400">绘图提示词（英文）:</span><br>' + escapeHtml(sc.image_prompt || '') + '</div>' +
                        '<div class="mt-1 break-words"><span class="text-gray-400">最终提示词:</span><br>' + escapeHtml(sc.final_prompt || '') + '</div>' +
                        '</details>' +
                        '</div></div>';
                });
                html += '</div>';
            }
            html += '</div></details>';
        });
        html += '</div>';
    });
    box.innerHTML = html;
}

function recordsPreviewImage(url) {
    const overlay = document.createElement('div');
    overlay.className = 'fixed inset-0 bg-black bg-opacity-90 flex items-center justify-center z-50 p-4';
    overlay.id = 'modalOverlay';
    overlay.onclick = closeModal;
    overlay.innerHTML = '<img src="' + url + '" class="max-h-[90vh] max-w-full object-contain rounded-xl">';
    document.body.appendChild(overlay);
}
