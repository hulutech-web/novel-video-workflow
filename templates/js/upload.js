// 上传小说：把本地文件夹（保持目录结构）上传到 input/ 目录，之后到「新工作流」页选择章节运行

function handleFolderUpload(files) {
    if (!files || files.length === 0) return;
    uploadMultipleFiles(Array.from(files), './input');
}

function uploadMultipleFiles(files, baseDir) {
    if (files.length === 0) return;

    const uploadStatus = document.getElementById('uploadStatus');
    const nextBtn = document.getElementById('uploadNextBtn');
    if (nextBtn) nextBtn.classList.add('hidden');
    if (uploadStatus) {
        uploadStatus.innerHTML = '<i class="fa-solid fa-spinner fa-spin mr-2"></i>开始上传 ' + files.length + ' 个文件…';
    }

    let okCount = 0;
    let failCount = 0;

    const uploadNext = function (index) {
        if (index >= files.length) {
            if (uploadStatus) {
                uploadStatus.innerHTML = '<span class="text-green-300"><i class="fa-solid fa-circle-check mr-2"></i>上传完成：成功 ' + okCount + ' 个' +
                    (failCount ? '，失败 ' + failCount + ' 个' : '') + '</span>' +
                    '<span class="block text-sm text-gray-300 mt-2">标准目录格式：<code>input/小说名/chapter_XX/chapter_XX.txt</code>，上传后请到「新工作流」页刷新章节列表并开始生成。</span>';
            }
            if (nextBtn) nextBtn.classList.remove('hidden');
            if (typeof loadPipelineChapters === 'function') loadPipelineChapters();
            const input = document.getElementById('folderInput');
            if (input) input.value = '';
            return;
        }

        const file = files[index];
        const formData = new FormData();
        formData.append('file', file);

        let filePath = file.webkitRelativePath || file.name;
        if (filePath.startsWith('./')) filePath = filePath.substring(2);

        let fullDestPath = baseDir;
        fullDestPath += (fullDestPath.endsWith('/') ? '' : '/') + filePath;
        let destDir = fullDestPath.substring(0, fullDestPath.lastIndexOf('/'));
        if (destDir === '') destDir = baseDir;
        formData.append('dir', destDir);

        if (uploadStatus) {
            uploadStatus.innerHTML = '<i class="fa-solid fa-spinner fa-spin mr-2"></i>上传中：' + escapeHtml(filePath) + '（' + (index + 1) + '/' + files.length + '）';
        }

        fetch('/api/files/upload', { method: 'POST', body: formData })
            .then(function (response) { return response.json(); })
            .then(function (data) {
                if (data.status === 'success') {
                    okCount++;
                } else {
                    failCount++;
                    console.error('上传失败: ' + (data.message || data.error || ''));
                }
                uploadNext(index + 1);
            })
            .catch(function (error) {
                failCount++;
                console.error('Error uploading file:', error);
                uploadNext(index + 1);
            });
    };

    uploadNext(0);
}

// 上传完成后前往新工作流
function uploadGoPipeline() {
    if (typeof loadPipelineChapters === 'function') loadPipelineChapters();
    switchTab('pipeline');
}
