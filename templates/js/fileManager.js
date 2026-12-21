// 文件管理：浏览 input / output 目录、预览文本/图片/音频、上传、删除、重新导入剪映草稿

let currentDirectory = 'input'; // 默认目录

function changeDirectory(dir) {
    currentDirectory = dir.startsWith('./') ? dir.substring(2) : dir;
    loadFileList(currentDirectory);
}

function loadFileManager() {
    loadFileList(currentDirectory || 'input');
}

// 加载文件列表
function loadFileList(dir) {
    let pathToUse = dir;
    if (!pathToUse.startsWith('./')) pathToUse = './' + pathToUse;

    fetch('/api/files/list?dir=' + encodeURIComponent(pathToUse))
        .then(function (response) { return response.json(); })
        .then(function (data) {
            const fileListDiv = document.getElementById('fileList');
            if (!fileListDiv) return;
            fileListDiv.innerHTML = '';
            const files = data.files || [];
            if (files.length === 0) {
                fileListDiv.innerHTML = '<div class="text-center py-16 text-2xl text-gray-300"><i class="fas fa-inbox text-6xl mb-6 opacity-50"></i><p>目录为空</p></div>';
                return;
            }

            const table = document.createElement('table');
            table.className = 'min-w-full divide-y divide-gray-600';
            table.innerHTML = '<thead class="bg-black bg-opacity-20"><tr>' +
                '<th class="px-6 py-5 text-left text-lg font-bold text-gray-300 uppercase tracking-wider rounded-tl-lg">名称</th>' +
                '<th class="px-6 py-5 text-left text-lg font-bold text-gray-300 uppercase tracking-wider">类型</th>' +
                '<th class="px-6 py-5 text-left text-lg font-bold text-gray-300 uppercase tracking-wider">大小</th>' +
                '<th class="px-6 py-5 text-left text-lg font-bold text-gray-300 uppercase tracking-wider">修改时间</th>' +
                '<th class="px-6 py-5 text-left text-lg font-bold text-gray-300 uppercase tracking-wider rounded-tr-lg">操作</th>' +
                '</tr></thead><tbody class="divide-y divide-gray-600"></tbody>';
            const tbody = table.querySelector('tbody');

            files.forEach(function (file) {
                const row = document.createElement('tr');
                row.className = 'hover:bg-white hover:bg-opacity-10 transition-colors duration-150';
                const fileTypeDisplay = file.isDir ? '📁' : getFileIconByType(file.type);
                const fileSizeDisplay = file.isDir ? '-' : formatFileSize(file.size);
                const safeName = escapeHtml(file.name);
                const jsName = escapeHtml(String(file.name).replace(/\\/g, '\\\\').replace(/'/g, "\\'"));
                let previewButton = '';
                if (!file.isDir && ['text', 'json', 'yaml', 'yml', 'xml', 'csv', 'log', 'md', 'image', 'audio', 'srt'].includes(file.type)) {
                    previewButton = '<button onclick="previewFile(\'' + jsName + '\')" class="text-blue-300 hover:text-blue-100 mr-5 text-lg transition-colors duration-150"><i class="fas fa-eye mr-2"></i>预览</button>';
                }
                const isOutputChapter = file.isDir && /^chapter_\d+$/.test(file.name) && currentDirectory.indexOf('output') !== -1;
                const jianyingButton = isOutputChapter
                    ? '<button onclick="sendToJianying(\'' + jsName + '\')" class="text-green-400 hover:text-green-200 mr-5 text-lg transition-colors duration-150" title="根据已有 timeline.json 重新生成并安装剪映草稿"><i class="fas fa-share mr-2"></i>重新导入剪映</button>'
                    : '';
                const modTime = new Date(file.modTime).toLocaleString();

                row.innerHTML = '<td class="px-6 py-6 whitespace-nowrap"><div class="flex items-center">' +
                    '<div class="mr-5 text-2xl opacity-80">' + fileTypeDisplay + '</div>' +
                    '<div class="text-xl font-medium text-gray-200"><span onclick="clickFileOrDir(\'' + jsName + '\', ' + !!file.isDir + ')" class="cursor-pointer hover:text-blue-300 transition-colors duration-150">' + safeName + '</span></div>' +
                    '</div></td>' +
                    '<td class="px-6 py-6 whitespace-nowrap text-xl text-gray-300">' + escapeHtml(file.type) + '</td>' +
                    '<td class="px-6 py-6 whitespace-nowrap text-xl text-gray-300">' + fileSizeDisplay + '</td>' +
                    '<td class="px-6 py-6 whitespace-nowrap text-xl text-gray-300">' + escapeHtml(modTime) + '</td>' +
                    '<td class="px-6 py-6 whitespace-nowrap text-xl font-medium">' + previewButton + jianyingButton +
                    '<button onclick="deleteFile(\'' + jsName + '\', ' + !!file.isDir + ')" class="text-red-400 hover:text-red-200 transition-colors duration-150"><i class="fas fa-trash mr-2"></i>删除</button>' +
                    '</td>';
                tbody.appendChild(row);
            });
            fileListDiv.appendChild(table);
        })
        .catch(function (error) {
            console.error('Error loading file list:', error);
            const fileListDiv = document.getElementById('fileList');
            if (fileListDiv) {
                fileListDiv.innerHTML = '<div class="text-red-400 p-8 text-center text-xl"><i class="fas fa-exclamation-triangle mr-3"></i>加载文件列表失败: ' + escapeHtml(error.message) + '</div>';
            }
        });
}

function getFileIconByType(fileType) {
    switch (fileType) {
        case 'image': return '🖼️';
        case 'video': return '🎬';
        case 'audio': return '🎵';
        case 'pdf': return '📄';
        case 'archive': return '📦';
        case 'text':
        case 'json':
        case 'yaml':
        case 'yml':
        case 'xml':
        case 'csv':
        case 'log':
        case 'md':
        case 'srt':
            return '📝';
        default: return '📄';
    }
}

function formatFileSize(bytes) {
    if (!bytes) return '0 Bytes';
    const k = 1024;
    const sizes = ['Bytes', 'KB', 'MB', 'GB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
}

function clickFileOrDir(name, isDir) {
    if (isDir) {
        let newPath = currentDirectory;
        if (newPath.endsWith('/')) newPath += name;
        else newPath += '/' + name;
        changeDirectory('./' + newPath);
    } else {
        previewFile(name);
    }
}

function previewFile(filename) {
    const fullPath = './' + currentDirectory + '/' + filename;
    const ext = filename.split('.').pop().toLowerCase();
    const imageExtensions = ['jpg', 'jpeg', 'png', 'gif', 'bmp', 'webp'];
    const audioExtensions = ['mp3', 'wav', 'ogg', 'm4a', 'flac'];
    const textExtensions = ['txt', 'json', 'yaml', 'yml', 'xml', 'csv', 'log', 'md', 'srt', 'ass', 'vtt'];

    if (imageExtensions.includes(ext)) {
        showImagePreview(convertToStaticPath(fullPath), filename);
    } else if (audioExtensions.includes(ext)) {
        showAudioPreview(convertToStaticPath(fullPath), filename);
    } else {
        // 文本/字幕/其他文件统一尝试按文本预览
        fetch('/api/files/content?path=' + encodeURIComponent(fullPath))
            .then(function (response) {
                if (!response.ok) throw new Error('HTTP ' + response.status);
                return response.text();
            })
            .then(function (content) { showTextPreview(content, filename); })
            .catch(function (error) {
                console.error('Error previewing file:', error);
                alert('无法预览文件: ' + error.message);
            });
    }
}

function convertToStaticPath(relativePath) {
    if (relativePath.startsWith('./input/')) return '/files/input/' + relativePath.substring(9);
    if (relativePath.startsWith('./output/')) return '/files/output/' + relativePath.substring(9);
    return relativePath;
}

function showTextPreview(content, filename) {
    const overlay = document.createElement('div');
    overlay.className = 'fixed inset-0 bg-black bg-opacity-50 flex items-center justify-center z-50 p-4';
    overlay.id = 'modalOverlay';
    overlay.onclick = function (e) { if (e.target === overlay) closeModal(); };
    overlay.innerHTML = '<div class="glass-effect rounded-2xl w-full max-w-4xl max-h-[90vh] flex flex-col border border-white border-opacity-30">' +
        '<div class="flex justify-between items-center p-6 border-b border-white border-opacity-30 rounded-t-2xl">' +
        '<h3 class="text-xl font-bold text-white">预览: ' + escapeHtml(filename) + '</h3>' +
        '<button onclick="closeModal()" class="text-gray-300 hover:text-white text-3xl leading-none"><i class="fas fa-times"></i></button></div>' +
        '<div class="p-6 flex-grow overflow-auto"><pre class="whitespace-pre-wrap break-words font-mono text-base text-gray-200 bg-black bg-opacity-30 p-6 rounded-xl">' + escapeHtml(content) + '</pre></div>' +
        '</div>';
    document.body.appendChild(overlay);
}

function showImagePreview(filePath, filename) {
    const overlay = document.createElement('div');
    overlay.className = 'fixed inset-0 bg-black bg-opacity-90 flex items-center justify-center z-50 p-4';
    overlay.id = 'modalOverlay';
    overlay.onclick = closeModal;
    overlay.innerHTML = '<div class="w-full max-w-6xl max-h-[90vh] flex flex-col" onclick="event.stopPropagation()">' +
        '<div class="flex justify-between items-center p-4 bg-black bg-opacity-30 rounded-t-2xl">' +
        '<h3 class="text-xl font-bold text-white">预览: ' + escapeHtml(filename) + '</h3>' +
        '<button onclick="closeModal()" class="text-gray-300 hover:text-white text-3xl leading-none"><i class="fas fa-times"></i></button></div>' +
        '<div class="flex-grow flex items-center justify-center p-4"><img src="' + filePath + '" alt="' + escapeHtml(filename) + '" class="max-h-[70vh] max-w-full object-contain rounded-xl"></div>' +
        '</div>';
    document.body.appendChild(overlay);
}

function showAudioPreview(filePath, filename) {
    const overlay = document.createElement('div');
    overlay.className = 'fixed inset-0 bg-black bg-opacity-50 flex items-center justify-center z-50 p-4';
    overlay.id = 'modalOverlay';
    overlay.onclick = function (e) { if (e.target === overlay) closeModal(); };
    overlay.innerHTML = '<div class="glass-effect rounded-2xl w-full max-w-2xl flex flex-col border border-white border-opacity-30">' +
        '<div class="flex justify-between items-center p-6 border-b border-white border-opacity-30 rounded-t-2xl">' +
        '<h3 class="text-xl font-bold text-white">播放: ' + escapeHtml(filename) + '</h3>' +
        '<button onclick="closeModal()" class="text-gray-300 hover:text-white text-3xl leading-none"><i class="fas fa-times"></i></button></div>' +
        '<div class="p-8 flex flex-col items-center"><div class="w-full max-w-md">' +
        '<div class="text-center mb-6"><i class="fas fa-music text-6xl text-blue-400 mb-4"></i><p class="text-xl text-white">' + escapeHtml(filename) + '</p></div>' +
        '<audio controls class="w-full h-12 rounded-lg" src="' + filePath + '"></audio>' +
        '</div></div></div>';
    document.body.appendChild(overlay);
}

function deleteFile(filename, isDir) {
    const confirmMessage = '确定要删除' + (isDir ? '目录' : '文件') + ' "' + filename + '" 吗？此操作不可撤销。';
    if (!confirm(confirmMessage)) return;
    const fullPath = './' + currentDirectory + '/' + filename;
    fetch('/api/files/delete?path=' + encodeURIComponent(fullPath), { method: 'DELETE' })
        .then(function (response) { return response.json(); })
        .then(function (data) {
            if (data.status === 'success') {
                loadFileList(currentDirectory);
            } else {
                alert('删除失败: ' + (data.message || data.error || ''));
            }
        })
        .catch(function (error) {
            console.error('Error deleting file:', error);
            alert('删除失败: ' + error.message);
        });
}

// 单文件上传（文件管理页）：仅允许上传到 input 目录
function handleFileUpload(files) {
    if (!files || files.length === 0) return;
    const file = files[0];
    const formData = new FormData();
    formData.append('file', file);
    formData.append('dir', './' + currentDirectory);
    fetch('/api/files/upload', { method: 'POST', body: formData })
        .then(function (response) { return response.json(); })
        .then(function (data) {
            if (data.status === 'success') {
                loadFileList(currentDirectory);
            } else {
                alert('上传失败: ' + (data.message || data.error || ''));
            }
        })
        .catch(function (error) { alert('上传失败: ' + error.message); });
    const input = document.getElementById('fileUpload');
    if (input) input.value = '';
}

// 重新生成并安装剪映草稿（新工作流 S7 逻辑，不重跑生图/配音）
function sendToJianying(folderName) {
    const outDir = currentDirectory.replace(/^\.\//, '') + '/' + folderName;
    if (!confirm('根据 ' + outDir + ' 下已有的 timeline.json 重新生成并安装剪映草稿？\n\n（不会重跑生图/配音；安装前请先关闭剪映）')) return;
    fetch('/api/pipeline/jianying', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ out_dir: outDir })
    })
        .then(function (response) { return response.json(); })
        .then(function (data) {
            if (data.status === 'success') {
                const r = data.result || {};
                alert('剪映草稿已生成并安装' + (r.installed_dir ? '：\n' + r.installed_dir : '') + '\n\n如果剪映已打开，请先完全退出再重新打开。');
            } else {
                alert('操作失败: ' + (data.error || '未知错误'));
            }
        })
        .catch(function (error) {
            alert('操作失败: ' + error.message);
        });
}

// 拖拽上传（上传页）
function initDragAndDrop() {
    const dropArea = document.getElementById('folderUploadArea');
    if (!dropArea) return;
    ['dragenter', 'dragover', 'dragleave', 'drop'].forEach(function (eventName) {
        dropArea.addEventListener(eventName, function (e) { e.preventDefault(); e.stopPropagation(); }, false);
    });
    ['dragenter', 'dragover'].forEach(function (eventName) {
        dropArea.addEventListener(eventName, function () {
            dropArea.style.borderColor = '#3b82f6';
            dropArea.style.backgroundColor = 'rgba(59, 130, 246, 0.1)';
        }, false);
    });
    ['dragleave', 'drop'].forEach(function (eventName) {
        dropArea.addEventListener(eventName, function () {
            dropArea.style.borderColor = '#9ca3af';
            dropArea.style.backgroundColor = 'transparent';
        }, false);
    });
    dropArea.addEventListener('drop', function (e) {
        const files = e.dataTransfer && e.dataTransfer.files;
        if (files && files.length > 0 && typeof handleFolderUpload === 'function') {
            handleFolderUpload(files);
        }
    }, false);
}

if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initDragAndDrop);
} else {
    initDragAndDrop();
}
