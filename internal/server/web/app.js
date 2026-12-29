(() => {
  'use strict';

  const state = {
    info: { fileManagerName: '文件管理器', port: 0, lanUrls: [] },
    tasks: [],
    selectedTaskId: null,
    collapsedGroups: new Set(),
    filterText: '',
    draftFolders: [],
    symlinkModalTarget: null,
    confirmTimers: new Map(),
    eventSource: null,
  };

  // --- Utilities ---
  const $ = (id) => document.getElementById(id);

  function formatBytes(bytes) {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let idx = 0;
    let val = bytes;
    while (val >= 1024 && idx < units.length - 1) {
      val /= 1024;
      idx++;
    }
    return `${val < 10 && idx > 0 ? val.toFixed(2) : val.toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
  }

  function formatTime(ms) {
    if (!ms) return '';
    const d = new Date(ms);
    return d.toLocaleString('zh-CN', {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
    });
  }

  function escapeHtml(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function statusLabel(status) {
    const map = {
      idle: '待开始',
      scanning: '扫描中',
      paused: '已暂停',
      completed: '已完成',
      stopped: '已停止',
      error: '出错',
    };
    return map[status] || status;
  }

  function phaseLabel(phase) {
    const map = {
      walking: '阶段 1/3 · 遍历目录并统计体积与扩展名',
      prefiltering: '阶段 2/3 · 初筛相同扩展名与相同体积',
      hashing: '阶段 3/3 · 并行计算 SHA-256 精确比对',
      done: '扫描完成',
    };
    return map[phase] || '准备中...';
  }

  function showToast(msg, type = 'info') {
    const container = $('toast-container');
    const el = document.createElement('div');
    el.className = `toast toast-${type}`;
    el.textContent = msg;
    container.appendChild(el);
    setTimeout(() => {
      el.style.opacity = '0';
      el.style.transition = 'opacity 0.25s';
      setTimeout(() => el.remove(), 260);
    }, 3600);
  }

  async function api(url, method = 'GET', body = null) {
    const opts = { method, headers: {} };
    if (body !== null) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(url, opts);
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `请求失败 (${res.status})`);
    }
    return data;
  }

  // --- Theme Management (Light / Dark / Auto with persistence) ---
  const darkMql = window.matchMedia('(prefers-color-scheme: dark)');

  function applyTheme(mode) {
    localStorage.setItem('dc_theme', mode);
    const resolved = mode === 'auto' ? (darkMql.matches ? 'dark' : 'light') : mode;
    document.documentElement.setAttribute('data-theme-mode', mode);
    document.documentElement.setAttribute('data-theme', resolved);
    document.querySelectorAll('.theme-btn').forEach((btn) => {
      btn.classList.toggle('active', btn.dataset.mode === mode);
    });
  }

  darkMql.addEventListener('change', () => {
    const saved = localStorage.getItem('dc_theme') || 'auto';
    if (saved === 'auto') applyTheme('auto');
  });

  // --- Drawer (Mobile/Tablet) ---
  function setDrawer(open) {
    $('sidebar').classList.toggle('open', open);
    $('drawer-backdrop').classList.toggle('open', open);
  }

  // --- Two-Click Inline Confirmation Helper ---
  function requireSecondClick(btn, key, confirmText, onConfirm) {
    if (btn.dataset.confirming === '1') {
      clearTimeout(state.confirmTimers.get(key));
      state.confirmTimers.delete(key);
      btn.dataset.confirming = '';
      btn.classList.remove('btn-confirming');
      btn.textContent = btn.dataset.origText || btn.textContent;
      onConfirm();
      return;
    }
    btn.dataset.origText = btn.textContent;
    btn.dataset.confirming = '1';
    btn.classList.add('btn-confirming');
    btn.textContent = confirmText;

    const timer = setTimeout(() => {
      btn.dataset.confirming = '';
      btn.classList.remove('btn-confirming');
      btn.textContent = btn.dataset.origText;
      state.confirmTimers.delete(key);
    }, 4000);
    state.confirmTimers.set(key, timer);
  }

  // --- State Sync ---
  function upsertTask(task) {
    const idx = state.tasks.findIndex((t) => t.id === task.id);
    if (idx >= 0) {
      state.tasks[idx] = task;
    } else {
      state.tasks.unshift(task);
    }
    if (!state.selectedTaskId && state.tasks.length > 0) {
      state.selectedTaskId = state.tasks[0].id;
    }
  }

  function getSelectedTask() {
    return state.tasks.find((t) => t.id === state.selectedTaskId) || null;
  }

  // --- Rendering ---
  function renderTaskList() {
    const listEl = $('task-list');
    $('task-count-badge').textContent = String(state.tasks.length);

    if (state.tasks.length === 0) {
      listEl.innerHTML = `<div style="padding:18px 8px;text-align:center;color:var(--text-muted);font-size:12.5px;">暂无任务，点击下方按钮创建</div>`;
      return;
    }

    listEl.innerHTML = state.tasks
      .map((t) => {
        const active = t.id === state.selectedTaskId ? 'active' : '';
        const groupsCount = t.progress?.duplicateGroups ?? (t.groups?.length || 0);
        const reclaim = formatBytes(t.progress?.reclaimableBytes || 0);
        return `
          <button class="task-item ${active}" data-task-id="${escapeHtml(t.id)}">
            <div class="task-item-top">
              <span class="task-item-name" title="${escapeHtml(t.name)}">${escapeHtml(t.name)}</span>
              <span class="status-dot-label status-${escapeHtml(t.status)}">
                <span class="status-dot"></span>${statusLabel(t.status)}
              </span>
            </div>
            <div class="task-item-meta">
              <span>${groupsCount} 组重复</span>
              <span>可省 ${reclaim}</span>
            </div>
          </button>
        `;
      })
      .join('');
  }

  function renderTaskDetail() {
    const task = getSelectedTask();
    if (!task) {
      $('empty-state').classList.remove('hidden');
      $('task-detail').classList.add('hidden');
      return;
    }

    $('empty-state').classList.add('hidden');
    $('task-detail').classList.remove('hidden');

    $('detail-title').textContent = task.name;
    const statusEl = $('detail-status');
    statusEl.className = `status-badge status-${task.status}`;
    statusEl.innerHTML = `<span class="status-dot"></span>${statusLabel(task.status)}`;

    $('detail-folders').innerHTML = (task.folders || [])
      .map((f) => `<span class="folder-chip" title="${escapeHtml(f)}">📁 ${escapeHtml(f)}</span>`)
      .join('');

    // Controls visibility
    const isScanning = task.status === 'scanning';
    const isPaused = task.status === 'paused';
    const btnStart = $('btn-start');
    const btnPause = $('btn-pause');
    const btnStop = $('btn-stop');
    const btnVerify = $('btn-verify');

    if (isScanning) {
      btnStart.classList.add('hidden');
      btnPause.classList.remove('hidden');
      btnStop.classList.remove('hidden');
      btnVerify.disabled = true;
    } else if (isPaused) {
      btnStart.classList.remove('hidden');
      btnStart.textContent = '继续扫描';
      btnPause.classList.add('hidden');
      btnStop.classList.remove('hidden');
      btnVerify.disabled = true;
    } else {
      btnStart.classList.remove('hidden');
      btnStart.textContent = '开始扫描';
      btnPause.classList.add('hidden');
      btnStop.classList.add('hidden');
      btnVerify.disabled = (task.groups || []).length === 0;
    }

    // Error banner
    const errEl = $('task-error-banner');
    if (task.error) {
      errEl.textContent = `扫描出错：${task.error}`;
      errEl.classList.remove('hidden');
    } else {
      errEl.classList.add('hidden');
    }

    // Verify summary banner
    const verifyEl = $('verify-banner');
    if (task.progress?.lastVerifySummary) {
      verifyEl.textContent = `上次存在性检查（${formatTime(task.progress.lastVerifiedAt)}）：${task.progress.lastVerifySummary}`;
      verifyEl.classList.remove('hidden');
    } else {
      verifyEl.classList.add('hidden');
    }

    renderProgress(task);
    renderStats(task);
    renderGroups(task);
  }

  function renderProgress(task) {
    const panel = $('progress-panel');
    const active = task.status === 'scanning' || task.status === 'paused';
    if (!active) {
      panel.classList.add('hidden');
      return;
    }
    panel.classList.remove('hidden');
    const p = task.progress || {};
    $('progress-phase').textContent = task.status === 'paused'
      ? `已暂停 · ${phaseLabel(p.phase)}`
      : phaseLabel(p.phase);

    const fill = $('progress-bar-fill');
    if (p.phase === 'hashing' && p.candidateFiles > 0) {
      const pct = Math.min(100, Math.round((p.hashedFiles / p.candidateFiles) * 100));
      fill.classList.remove('indeterminate');
      fill.style.width = `${pct}%`;
      $('progress-numbers').textContent = `哈希 ${p.hashedFiles} / ${p.candidateFiles} (${pct}%)`;
    } else {
      fill.classList.add('indeterminate');
      $('progress-numbers').textContent = `已遍历 ${p.scannedFiles || 0} 个文件 · ${formatBytes(p.scannedBytes || 0)}`;
    }
    $('progress-path').textContent = p.currentPath || '';
  }

  function renderStats(task) {
    const p = task.progress || {};
    $('stat-scanned').textContent = (p.scannedFiles || 0).toLocaleString('zh-CN');
    $('stat-groups').textContent = String(p.duplicateGroups ?? (task.groups?.length || 0));
    $('stat-dup-files').textContent = String(p.duplicateFiles || 0);
    $('stat-reclaimable').textContent = formatBytes(p.reclaimableBytes || 0);
  }

  function renderGroups(task) {
    const container = $('groups-container');
    const groups = task.groups || [];
    const q = state.filterText.trim().toLowerCase();

    if (groups.length === 0) {
      let msg = '点击上方“开始扫描”查找重复文件。';
      if (task.status === 'scanning') msg = '正在高速扫描中，请稍候...';
      else if (task.status === 'completed') msg = '太棒了，当前目录未发现重复文件！';
      else if (task.status === 'stopped') msg = '扫描已停止，可随时重新开始。';
      container.innerHTML = `<div class="card" style="padding:36px 18px;text-align:center;color:var(--text-secondary);">${msg}</div>`;
      return;
    }

    const filtered = q
      ? groups.filter((g) => {
          if ((g.ext || '').toLowerCase().includes(q)) return true;
          if ((g.hash || '').toLowerCase().includes(q)) return true;
          return (g.files || []).some(
            (f) => f.name.toLowerCase().includes(q) || f.path.toLowerCase().includes(q)
          );
        })
      : groups;

    if (filtered.length === 0) {
      container.innerHTML = `<div class="card" style="padding:28px 18px;text-align:center;color:var(--text-secondary);">没有匹配“${escapeHtml(state.filterText)}”的重复分组</div>`;
      return;
    }

    const fmName = state.info.fileManagerName || '文件管理器';

    container.innerHTML = filtered
      .map((g) => {
        const collapsed = state.collapsedGroups.has(g.id) ? 'collapsed' : '';
        const extLabel = g.ext ? g.ext : '无扩展名';
        const reclaim = g.files.length > 1 ? formatBytes(g.size * (g.files.length - 1)) : '0 B';
        const symlinks = g.symlinks || [];
        const shortHash = (g.hash || '').slice(0, 12);

        const filesHtml = (g.files || [])
          .map((f) => {
            const isKeep = f.id === g.keepFileId;
            return `
              <div class="file-row ${isKeep ? 'is-keep' : ''}" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}">
                <div class="file-row-top">
                  ${
                    isKeep
                      ? `<span class="keep-badge">建议保留</span>`
                      : `<button class="btn btn-secondary btn-xs" data-action="set-keep" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}" title="设为建议保留（同步更新受管软链接）">设为保留</button>`
                  }
                  <span class="file-name">${escapeHtml(f.name)}</span>
                  <div class="file-inline-actions">
                    <button class="btn btn-secondary btn-xs" data-action="open-file" data-path="${escapeHtml(f.path)}" title="使用默认应用打开">打开</button>
                    <button class="btn btn-secondary btn-xs" data-action="reveal-file" data-path="${escapeHtml(f.path)}" title="在${escapeHtml(fmName)}中显示">在${escapeHtml(fmName)}查看</button>
                    ${
                      !isKeep
                        ? `<button class="btn btn-link-accent btn-xs" data-action="convert-symlink" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}" title="删除此重复文件并在原位创建指向建议保留文件的软链接">转为软链接</button>`
                        : ''
                    }
                    <button class="btn btn-danger-outline btn-xs" data-action="delete-file" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}" title="${isKeep ? '删除建议保留文件（将自动切换另一个文件为建议保留）' : '删除此重复文件（需二次点击确认）'}">删除</button>
                  </div>
                </div>
                <div class="file-row-sub">
                  <span class="file-dir" title="${escapeHtml(f.path)}">${escapeHtml(f.dir)}</span>
                  <span class="file-mtime">${formatTime(f.modTime)}</span>
                </div>
              </div>
            `;
          })
          .join('');

        const symlinksHtml = symlinks.length > 0
          ? `
            <div class="symlinks-block">
              <div class="symlinks-header">
                <span>🔗 受管软链接 (${symlinks.length}) · 自动维护指向最新“建议保留”文件</span>
              </div>
              ${symlinks
                .map(
                  (s) => `
                  <div class="symlink-row">
                    <div class="symlink-paths">
                      <strong>${escapeHtml(s.path)}</strong> → ${escapeHtml(s.target)}
                    </div>
                    <div class="file-inline-actions">
                      <button class="btn btn-secondary btn-xs" data-action="reveal-file" data-path="${escapeHtml(s.path)}">查看位置</button>
                      <button class="btn btn-danger-outline btn-xs" data-action="delete-symlink" data-group-id="${escapeHtml(g.id)}" data-symlink-id="${escapeHtml(s.id)}">移除链接</button>
                    </div>
                  </div>
                `
                )
                .join('')}
            </div>
          `
          : '';

        return `
          <article class="group-card ${collapsed}" data-group-id="${escapeHtml(g.id)}">
            <div class="group-header" data-action="toggle-group" data-group-id="${escapeHtml(g.id)}">
              <div class="group-header-left">
                <svg class="chevron" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="m6 9 6 6 6-6"/></svg>
                <span class="ext-badge">${escapeHtml(extLabel)}</span>
                <span class="group-meta-text">${formatBytes(g.size)} × ${g.files.length}</span>
                <span class="group-sub-meta">可省 ${reclaim}</span>
                ${symlinks.length > 0 ? `<span class="pill" style="background:var(--link-soft);color:var(--link-accent);">🔗 ${symlinks.length}</span>` : ''}
                <span class="hash-chip" title="SHA-256: ${escapeHtml(g.hash)}">${escapeHtml(shortHash)}</span>
              </div>
              <div class="group-header-actions" onclick="event.stopPropagation()">
                ${
                  g.files.length > 1
                    ? `<button class="btn btn-link-accent btn-xs" data-action="convert-group-symlinks" data-group-id="${escapeHtml(g.id)}" title="将本组所有非保留文件替换为指向保留文件的软链接">全部转为软链接</button>`
                    : ''
                }
                <button class="btn btn-secondary btn-xs" data-action="open-symlink-modal" data-group-id="${escapeHtml(g.id)}">新建软链接</button>
              </div>
            </div>
            <div class="group-body">
              ${filesHtml}
              ${symlinksHtml}
            </div>
          </article>
        `;
      })
      .join('');
  }

  // --- Modals ---
  function openModal(id) {
    $(id).classList.remove('hidden');
  }

  function closeModal(id) {
    $(id).classList.add('hidden');
  }

  function renderDraftFolders() {
    const el = $('selected-folders-list');
    if (state.draftFolders.length === 0) {
      el.innerHTML = `<div style="font-size:12px;color:var(--text-muted);padding:4px 0;">尚未添加文件夹</div>`;
      return;
    }
    el.innerHTML = state.draftFolders
      .map(
        (f, idx) => `
        <div class="selected-folder-item">
          <span>${escapeHtml(f)}</span>
          <button type="button" class="icon-btn" data-remove-folder="${idx}" title="移除">✕</button>
        </div>
      `
      )
      .join('');
  }

  function openCreateModal() {
    state.draftFolders = [];
    $('input-task-name').value = '';
    $('input-manual-folder').value = '';
    $('chk-skip-empty').checked = false;
    $('chk-auto-start').checked = true;
    renderDraftFolders();
    openModal('modal-create');
  }

  // --- SSE Real-Time Connection ---
  function connectSSE() {
    if (state.eventSource) state.eventSource.close();
    const es = new EventSource('/api/events');
    state.eventSource = es;

    es.onmessage = (e) => {
      try {
        const ev = JSON.parse(e.data);
        if (ev.type === 'task_created' || ev.type === 'task_updated') {
          if (ev.data) {
            upsertTask(ev.data);
            renderTaskList();
            if (ev.taskId === state.selectedTaskId) {
              renderTaskDetail();
            }
          }
        } else if (ev.type === 'task_deleted') {
          state.tasks = state.tasks.filter((t) => t.id !== ev.taskId);
          if (state.selectedTaskId === ev.taskId) {
            state.selectedTaskId = state.tasks[0]?.id || null;
          }
          renderTaskList();
          renderTaskDetail();
        } else if (ev.type === 'task_progress') {
          const t = state.tasks.find((item) => item.id === ev.taskId);
          if (t && ev.data) {
            t.progress = ev.data;
            if (ev.taskId === state.selectedTaskId) {
              renderProgress(t);
              renderStats(t);
            }
          }
        }
      } catch (_) {}
    };

    es.onerror = () => {
      // Browser EventSource auto-reconnects automatically.
    };
  }

  // --- Event Bindings ---
  function bindEvents() {
    // Theme buttons
    document.querySelectorAll('.theme-btn').forEach((btn) => {
      btn.addEventListener('click', () => applyTheme(btn.dataset.mode));
    });

    // Drawer
    $('btn-drawer-toggle').addEventListener('click', () => setDrawer(true));
    $('btn-drawer-close').addEventListener('click', () => setDrawer(false));
    $('drawer-backdrop').addEventListener('click', () => setDrawer(false));

    // Create task triggers
    ['btn-new-task-top', 'btn-new-task-side', 'btn-new-task-empty'].forEach((id) => {
      $(id).addEventListener('click', openCreateModal);
    });

    // Close modal buttons
    document.querySelectorAll('.modal-close').forEach((btn) => {
      btn.addEventListener('click', () => closeModal(btn.dataset.close));
    });

    // System folder picker in Create Modal
    $('btn-pick-folder').addEventListener('click', async () => {
      const btn = $('btn-pick-folder');
      btn.disabled = true;
      try {
        const res = await api('/api/system/pick-folder', 'POST', { prompt: '选择要扫描重复文件的文件夹' });
        if (!res.cancelled && res.path) {
          if (!state.draftFolders.includes(res.path)) {
            state.draftFolders.push(res.path);
            renderDraftFolders();
          }
        }
      } catch (err) {
        showToast(err.message, 'error');
      } finally {
        btn.disabled = false;
      }
    });

    // Manual folder add
    const addManualFolder = () => {
      const val = $('input-manual-folder').value.trim();
      if (!val) return;
      if (!state.draftFolders.includes(val)) {
        state.draftFolders.push(val);
        renderDraftFolders();
      }
      $('input-manual-folder').value = '';
    };
    $('btn-add-manual-folder').addEventListener('click', addManualFolder);
    $('input-manual-folder').addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        addManualFolder();
      }
    });

    $('selected-folders-list').addEventListener('click', (e) => {
      const btn = e.target.closest('[data-remove-folder]');
      if (!btn) return;
      const idx = Number(btn.dataset.removeFolder);
      state.draftFolders.splice(idx, 1);
      renderDraftFolders();
    });

    // Confirm create task
    $('btn-confirm-create').addEventListener('click', async () => {
      addManualFolder();
      if (state.draftFolders.length === 0) {
        showToast('请至少选择一个文件夹', 'warning');
        return;
      }
      const btn = $('btn-confirm-create');
      btn.disabled = true;
      try {
        const task = await api('/api/tasks', 'POST', {
          name: $('input-task-name').value.trim(),
          folders: state.draftFolders,
          skipEmpty: $('chk-skip-empty').checked,
          autoStart: $('chk-auto-start').checked,
        });
        upsertTask(task);
        state.selectedTaskId = task.id;
        closeModal('modal-create');
        setDrawer(false);
        renderTaskList();
        renderTaskDetail();
        showToast(`任务“${task.name}”已创建`, 'success');
      } catch (err) {
        showToast(err.message, 'error');
      } finally {
        btn.disabled = false;
      }
    });

    // Select task from sidebar
    $('task-list').addEventListener('click', (e) => {
      const item = e.target.closest('.task-item');
      if (!item) return;
      state.selectedTaskId = item.dataset.taskId;
      state.filterText = '';
      $('filter-input').value = '';
      setDrawer(false);
      renderTaskList();
      renderTaskDetail();
    });

    // Rename task
    $('btn-rename-task').addEventListener('click', () => {
      const task = getSelectedTask();
      if (!task) return;
      $('input-rename-task').value = task.name;
      openModal('modal-rename');
      setTimeout(() => $('input-rename-task').focus(), 50);
    });

    const submitRename = async () => {
      const task = getSelectedTask();
      if (!task) return;
      const newName = $('input-rename-task').value.trim();
      if (!newName) {
        showToast('任务名称不能为空', 'warning');
        return;
      }
      try {
        const updated = await api(`/api/tasks/${task.id}`, 'PATCH', { name: newName });
        upsertTask(updated);
        closeModal('modal-rename');
        renderTaskList();
        renderTaskDetail();
        showToast('任务已重命名', 'success');
      } catch (err) {
        showToast(err.message, 'error');
      }
    };
    $('btn-confirm-rename').addEventListener('click', submitRename);
    $('input-rename-task').addEventListener('keydown', (e) => {
      if (e.key === 'Enter') submitRename();
    });

    // Scan controls
    $('btn-start').addEventListener('click', async () => {
      const task = getSelectedTask();
      if (!task) return;
      try {
        const updated = await api(`/api/tasks/${task.id}/start`, 'POST');
        upsertTask(updated);
        renderTaskList();
        renderTaskDetail();
      } catch (err) {
        showToast(err.message, 'error');
      }
    });

    $('btn-pause').addEventListener('click', async () => {
      const task = getSelectedTask();
      if (!task) return;
      try {
        const updated = await api(`/api/tasks/${task.id}/pause`, 'POST');
        upsertTask(updated);
        renderTaskList();
        renderTaskDetail();
      } catch (err) {
        showToast(err.message, 'error');
      }
    });

    $('btn-stop').addEventListener('click', async () => {
      const task = getSelectedTask();
      if (!task) return;
      try {
        const updated = await api(`/api/tasks/${task.id}/stop`, 'POST');
        upsertTask(updated);
        renderTaskList();
        renderTaskDetail();
        showToast('扫描已停止', 'info');
      } catch (err) {
        showToast(err.message, 'error');
      }
    });

    $('btn-rescan').addEventListener('click', async () => {
      const task = getSelectedTask();
      if (!task) return;
      try {
        const updated = await api(`/api/tasks/${task.id}/rescan`, 'POST');
        upsertTask(updated);
        renderTaskList();
        renderTaskDetail();
        showToast('已开始重新扫描', 'info');
      } catch (err) {
        showToast(err.message, 'error');
      }
    });

    $('btn-verify').addEventListener('click', async () => {
      const task = getSelectedTask();
      if (!task) return;
      const btn = $('btn-verify');
      btn.disabled = true;
      try {
        const data = await api(`/api/tasks/${task.id}/verify`, 'POST');
        upsertTask(data.task);
        renderTaskList();
        renderTaskDetail();
        showToast(data.result.summary, 'success');
      } catch (err) {
        showToast(err.message, 'error');
      } finally {
        btn.disabled = false;
      }
    });

    $('btn-delete-task').addEventListener('click', (e) => {
      const task = getSelectedTask();
      if (!task) return;
      requireSecondClick(e.currentTarget, `del-task-${task.id}`, '确认删除任务?', async () => {
        try {
          await api(`/api/tasks/${task.id}`, 'DELETE');
          state.tasks = state.tasks.filter((t) => t.id !== task.id);
          state.selectedTaskId = state.tasks[0]?.id || null;
          renderTaskList();
          renderTaskDetail();
          showToast('任务已删除', 'info');
        } catch (err) {
          showToast(err.message, 'error');
        }
      });
    });

    // Filter & Collapse/Expand All
    $('filter-input').addEventListener('input', (e) => {
      state.filterText = e.target.value;
      const task = getSelectedTask();
      if (task) renderGroups(task);
    });

    $('btn-collapse-all').addEventListener('click', () => {
      const task = getSelectedTask();
      if (!task) return;
      (task.groups || []).forEach((g) => state.collapsedGroups.add(g.id));
      renderGroups(task);
    });

    $('btn-expand-all').addEventListener('click', () => {
      const task = getSelectedTask();
      if (!task) return;
      (task.groups || []).forEach((g) => state.collapsedGroups.delete(g.id));
      renderGroups(task);
    });

    // Delegated group & file actions
    $('groups-container').addEventListener('click', async (e) => {
      const target = e.target.closest('[data-action]');
      if (!target) return;
      const action = target.dataset.action;
      const task = getSelectedTask();
      if (!task) return;

      if (action === 'toggle-group') {
        const gid = target.dataset.groupId;
        if (state.collapsedGroups.has(gid)) state.collapsedGroups.delete(gid);
        else state.collapsedGroups.add(gid);
        const card = target.closest('.group-card');
        if (card) card.classList.toggle('collapsed', state.collapsedGroups.has(gid));
        return;
      }

      if (action === 'open-file') {
        try {
          await api('/api/system/open', 'POST', { path: target.dataset.path });
        } catch (err) {
          showToast(err.message, 'error');
        }
        return;
      }

      if (action === 'reveal-file') {
        try {
          await api('/api/system/reveal', 'POST', { path: target.dataset.path });
        } catch (err) {
          showToast(err.message, 'error');
        }
        return;
      }

      if (action === 'set-keep') {
        try {
          const updated = await api(`/api/tasks/${task.id}/keep`, 'POST', {
            groupId: target.dataset.groupId,
            fileId: target.dataset.fileId,
          });
          upsertTask(updated);
          renderTaskDetail();
          showToast('已更新建议保留文件，并自动同步受管软链接', 'success');
        } catch (err) {
          showToast(err.message, 'error');
        }
        return;
      }

      if (action === 'delete-file') {
        const gid = target.dataset.groupId;
        const fid = target.dataset.fileId;
        requireSecondClick(target, `del-file-${fid}`, '确认删除?', async () => {
          try {
            const updated = await api(`/api/tasks/${task.id}/delete-file`, 'POST', {
              groupId: gid,
              fileId: fid,
            });
            upsertTask(updated);
            renderTaskList();
            renderTaskDetail();
            showToast('文件已删除', 'success');
          } catch (err) {
            showToast(err.message, 'error');
          }
        });
        return;
      }

      if (action === 'convert-symlink') {
        const gid = target.dataset.groupId;
        const fid = target.dataset.fileId;
        requireSecondClick(target, `sym-file-${fid}`, '确认转为软链接?', async () => {
          try {
            const updated = await api(`/api/tasks/${task.id}/symlink/convert`, 'POST', {
              groupId: gid,
              fileId: fid,
            });
            upsertTask(updated);
            renderTaskList();
            renderTaskDetail();
            showToast('已替换为指向建议保留文件的软链接', 'success');
          } catch (err) {
            showToast(err.message, 'error');
          }
        });
        return;
      }

      if (action === 'convert-group-symlinks') {
        const gid = target.dataset.groupId;
        requireSecondClick(target, `sym-grp-${gid}`, '确认全部转换?', async () => {
          try {
            const updated = await api(`/api/tasks/${task.id}/symlink/convert-group`, 'POST', {
              groupId: gid,
            });
            upsertTask(updated);
            renderTaskList();
            renderTaskDetail();
            showToast('已将该组所有非保留文件转换为软链接', 'success');
          } catch (err) {
            showToast(err.message, 'error');
          }
        });
        return;
      }

      if (action === 'open-symlink-modal') {
        state.symlinkModalTarget = { taskId: task.id, groupId: target.dataset.groupId };
        $('input-symlink-path').value = '';
        openModal('modal-symlink');
        return;
      }

      if (action === 'delete-symlink') {
        const gid = target.dataset.groupId;
        const sid = target.dataset.symlinkId;
        requireSecondClick(target, `del-sym-${sid}`, '确认移除?', async () => {
          try {
            const updated = await api(`/api/tasks/${task.id}/symlink/delete`, 'POST', {
              groupId: gid,
              symlinkId: sid,
            });
            upsertTask(updated);
            renderTaskDetail();
            showToast('软链接已移除', 'info');
          } catch (err) {
            showToast(err.message, 'error');
          }
        });
      }
    });

    // Symlink modal folder picker & submit
    $('btn-pick-symlink-dir').addEventListener('click', async () => {
      const btn = $('btn-pick-symlink-dir');
      btn.disabled = true;
      try {
        const res = await api('/api/system/pick-folder', 'POST', { prompt: '选择软链接存放目录' });
        if (!res.cancelled && res.path) {
          $('input-symlink-path').value = res.path;
        }
      } catch (err) {
        showToast(err.message, 'error');
      } finally {
        btn.disabled = false;
      }
    });

    $('btn-confirm-symlink').addEventListener('click', async () => {
      const ctx = state.symlinkModalTarget;
      if (!ctx) return;
      const linkPath = $('input-symlink-path').value.trim();
      if (!linkPath) {
        showToast('请输入或选择软链接路径', 'warning');
        return;
      }
      try {
        const updated = await api(`/api/tasks/${ctx.taskId}/symlink/create`, 'POST', {
          groupId: ctx.groupId,
          linkPath,
        });
        upsertTask(updated);
        closeModal('modal-symlink');
        renderTaskDetail();
        showToast('软链接已创建并纳入自动维护', 'success');
      } catch (err) {
        showToast(err.message, 'error');
      }
    });
  }

  // --- Bootstrap ---
  async function init() {
    applyTheme(localStorage.getItem('dc_theme') || 'auto');
    bindEvents();

    try {
      const [info, tasksResp] = await Promise.all([
        api('/api/info'),
        api('/api/tasks'),
      ]);
      state.info = info;
      const badgeText = info.lanUrls && info.lanUrls.length > 0
        ? `端口 ${info.port} · 局域网 ${info.lanUrls[0].replace(/^https?:\/\//, '')}`
        : `端口 ${info.port} · v${info.version}`;
      $('server-badge').textContent = badgeText;

      state.tasks = tasksResp.tasks || [];
      if (state.tasks.length > 0) {
        state.selectedTaskId = state.tasks[0].id;
      }
      renderTaskList();
      renderTaskDetail();
    } catch (err) {
      $('server-badge').textContent = '连接失败';
      showToast('无法连接后端服务：' + err.message, 'error');
    }

    connectSSE();
  }

  init();
})();
