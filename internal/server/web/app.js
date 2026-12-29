(() => {
  'use strict';

  const PAGE_SIZE = 40;

  const state = {
    info: {
      fileManagerName: '文件管理器',
      port: 0,
      lanUrls: [],
      trashSupported: true,
      trashReason: '',
      settings: { preferTrash: true },
    },
    tasks: [],
    selectedTaskId: null,
    collapsedGroups: new Set(),
    filterText: '',
    filterExt: '',
    filterDepth: '',
    filterTimeField: 'modTime',
    filterTimeStart: '',
    filterTimeEnd: '',
    sortField: 'reclaimable',
    sortDir: 'desc',
    filteredGroups: [],
    renderedCount: 0,
    draftFolders: [],
    symlinkModalTarget: null,
    pendingPermanentAction: null,
    confirmTimers: new Map(),
    lastTaskVersions: new Map(),
    eventSource: null,
    observer: null,
  };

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
    const pad = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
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

  function willUseTrash() {
    return Boolean(state.info.trashSupported && state.info.settings?.preferTrash);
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
      const err = new Error(data.error || `请求失败 (${res.status})`);
      err.code = data.code || '';
      err.status = res.status;
      throw err;
    }
    return data;
  }

  // --- Path Depth Relative to Task Root Folders ---
  function normalizeSep(p) {
    return String(p || '').replace(/\\/g, '/').replace(/\/+$/, '');
  }

  function getFileDepth(fileDir, taskFolders) {
    const normDir = normalizeSep(fileDir);
    let best = null;
    for (const root of taskFolders || []) {
      const normRoot = normalizeSep(root);
      if (!normRoot) continue;
      if (normDir === normRoot) return 0;
      if (normDir.startsWith(normRoot + '/')) {
        const rel = normDir.slice(normRoot.length + 1);
        const depth = rel ? rel.split('/').filter(Boolean).length : 0;
        if (best === null || depth < best) best = depth;
      }
    }
    if (best !== null) return best;
    return normDir.split('/').filter(Boolean).length;
  }

  function getKeepFile(g) {
    return (g.files || []).find((f) => f.id === g.keepFileId) || (g.files || [])[0] || null;
  }

  // --- Theme Management ---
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

  // --- Trash Settings UI ---
  function renderTrashUI() {
    const chk = $('chk-prefer-trash');
    const wrap = $('trash-toggle-wrap');
    const label = $('trash-toggle-label');
    const banner = $('trash-unsupported-banner');

    chk.checked = Boolean(state.info.settings?.preferTrash);
    if (!state.info.trashSupported) {
      chk.disabled = true;
      wrap.classList.add('trash-unsupported');
      label.textContent = '回收站不可用';
      wrap.title = state.info.trashReason || '当前系统不支持回收站，删除将会永久删除文件';
      banner.textContent = `⚠️ ${state.info.trashReason || '当前系统不支持回收站，每次删除或转为软链接都将永久删除源文件。'}`;
      banner.classList.remove('hidden');
    } else {
      chk.disabled = false;
      wrap.classList.remove('trash-unsupported');
      label.textContent = chk.checked ? '优先放入回收站' : '直接永久删除';
      wrap.title = chk.checked
        ? '删除文件或转为软链接时，优先将源文件放入系统回收站'
        : '已关闭回收站：删除文件或转为软链接将永久删除源文件';
      banner.classList.add('hidden');
    }
  }

  // --- Drawer ---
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
    }, 4500);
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
    if (task.updatedAt) {
      state.lastTaskVersions.set(task.id, task.updatedAt);
    }
    if (!state.selectedTaskId && state.tasks.length > 0) {
      state.selectedTaskId = state.tasks[0].id;
    }
  }

  function getSelectedTask() {
    return state.tasks.find((t) => t.id === state.selectedTaskId) || null;
  }

  // --- Populate Extension Filter Options ---
  function populateExtFilter(task) {
    const sel = $('filter-ext');
    const prev = state.filterExt;
    const counts = new Map();
    for (const g of task.groups || []) {
      const ext = g.ext || '__none__';
      counts.set(ext, (counts.get(ext) || 0) + 1);
    }
    const entries = Array.from(counts.entries()).sort((a, b) => b[1] - a[1]);
    sel.innerHTML = `<option value="">全部扩展名 (${(task.groups || []).length})</option>` +
      entries
        .map(([ext, cnt]) => {
          const label = ext === '__none__' ? '无扩展名' : ext;
          return `<option value="${escapeHtml(ext)}">${escapeHtml(label)} (${cnt})</option>`;
        })
        .join('');
    sel.value = counts.has(prev) ? prev : '';
    state.filterExt = sel.value;
  }

  function updateFilterBadge() {
    let active = 0;
    if (state.filterExt) active++;
    if (state.filterDepth !== '') active++;
    if (state.filterTimeStart) active++;
    if (state.filterTimeEnd) active++;
    const badge = $('filter-active-badge');
    if (active > 0) {
      badge.textContent = String(active);
      badge.classList.remove('hidden');
    } else {
      badge.classList.add('hidden');
    }
  }

  // --- Filter & Sort Pipeline ---
  function computeFilteredAndSortedGroups(task) {
    const groups = task.groups || [];
    const q = state.filterText.trim().toLowerCase();
    const extFilter = state.filterExt;
    const depthFilter = state.filterDepth;
    const timeField = state.filterTimeField || 'modTime';
    const startMs = state.filterTimeStart ? Date.parse(state.filterTimeStart) : null;
    const endMs = state.filterTimeEnd ? Date.parse(state.filterTimeEnd) : null;
    const roots = task.folders || [];

    const matched = groups.filter((g) => {
      if (extFilter) {
        const gExt = g.ext || '__none__';
        if (gExt !== extFilter) return false;
      }

      const files = g.files || [];

      if (depthFilter !== '') {
        const depthOk = files.some((f) => {
          const d = getFileDepth(f.dir, roots);
          if (depthFilter === '5+') return d >= 5;
          return d === Number(depthFilter);
        });
        if (!depthOk) return false;
      }

      if (startMs !== null || endMs !== null) {
        const timeOk = files.some((f) => {
          const ts = timeField === 'createTime' ? (f.createTime || f.modTime || 0) : (f.modTime || 0);
          if (startMs !== null && ts < startMs) return false;
          if (endMs !== null && ts > endMs) return false;
          return true;
        });
        if (!timeOk) return false;
      }

      if (q) {
        if ((g.ext || '').toLowerCase().includes(q)) return true;
        if ((g.hash || '').toLowerCase().includes(q)) return true;
        const textOk = files.some((f) => {
          if ((f.name || '').toLowerCase().includes(q)) return true;
          if ((f.path || '').toLowerCase().includes(q)) return true;
          if (formatTime(f.modTime).toLowerCase().includes(q)) return true;
          if (f.createTime && formatTime(f.createTime).toLowerCase().includes(q)) return true;
          return false;
        });
        if (!textOk) return false;
      }

      return true;
    });

    const dirMul = state.sortDir === 'asc' ? 1 : -1;
    const field = state.sortField;

    matched.sort((a, b) => {
      let cmp = 0;
      if (field === 'reclaimable') {
        const ra = a.files.length > 1 ? a.size * (a.files.length - 1) : 0;
        const rb = b.files.length > 1 ? b.size * (b.files.length - 1) : 0;
        cmp = ra - rb;
      } else if (field === 'size') {
        cmp = (a.size || 0) - (b.size || 0);
      } else if (field === 'name') {
        const na = (getKeepFile(a)?.name || '').toLowerCase();
        const nb = (getKeepFile(b)?.name || '').toLowerCase();
        cmp = na.localeCompare(nb, 'zh-CN');
      } else if (field === 'modTime') {
        const ta = getKeepFile(a)?.modTime || 0;
        const tb = getKeepFile(b)?.modTime || 0;
        cmp = ta - tb;
      } else if (field === 'createTime') {
        const ca = getKeepFile(a)?.createTime || getKeepFile(a)?.modTime || 0;
        const cb = getKeepFile(b)?.createTime || getKeepFile(b)?.modTime || 0;
        cmp = ca - cb;
      }
      if (cmp === 0) return (a.hash || '').localeCompare(b.hash || '');
      return cmp * dirMul;
    });

    return matched;
  }

  // --- Single Group Card HTML Builder ---
  function buildGroupCardHtml(g, taskFolders) {
    const fmName = state.info.fileManagerName || '文件管理器';
    const trashActive = willUseTrash();
    const collapsed = state.collapsedGroups.has(g.id) ? 'collapsed' : '';
    const extLabel = g.ext ? g.ext : '无扩展名';
    const dupCount = Math.max(0, (g.files || []).length - 1);
    const reclaim = dupCount > 0 ? formatBytes(g.size * dupCount) : '0 B';
    const symlinks = g.symlinks || [];
    const shortHash = (g.hash || '').slice(0, 12);

    const filesHtml = (g.files || [])
      .map((f) => {
        const isKeep = f.id === g.keepFileId;
        const exactBytes = `${(f.size || 0).toLocaleString('zh-CN')} 字节`;
        const depth = getFileDepth(f.dir, taskFolders);
        const delTitle = trashActive
          ? (isKeep ? '移至回收站（将自动切换另一个文件为建议保留）' : '移至回收站（二次点击确认）')
          : '⚠️ 当前将永久删除此文件（二次点击确认）';
        const ctimeStr = f.createTime ? `创建 ${formatTime(f.createTime)}` : '';
        return `
          <div class="file-row ${isKeep ? 'is-keep' : ''}" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}">
            <div class="file-row-top">
              ${
                isKeep
                  ? `<span class="keep-badge">建议保留</span>`
                  : `<button class="btn btn-secondary btn-xs" data-action="set-keep" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}" title="设为建议保留（同步更新受管软链接）">设为保留</button>`
              }
              <span class="file-name">${escapeHtml(f.name)}</span>
              <span class="file-size-chip" title="${escapeHtml(exactBytes)}">${formatBytes(f.size)}</span>
              <div class="file-inline-actions">
                <button class="btn btn-secondary btn-xs" data-action="open-file" data-path="${escapeHtml(f.path)}" title="使用默认应用打开">打开</button>
                <button class="btn btn-secondary btn-xs" data-action="reveal-file" data-path="${escapeHtml(f.path)}" title="在${escapeHtml(fmName)}中显示">在${escapeHtml(fmName)}查看</button>
                ${
                  !isKeep
                    ? `<button class="btn btn-link-accent btn-xs" data-action="convert-symlink" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}" title="${trashActive ? '将源文件移至回收站并在原位创建指向建议保留文件的软链接' : '⚠️ 将永久删除源文件并在原位创建软链接'}">转为软链接</button>`
                    : ''
                }
                <button class="btn btn-danger-outline btn-xs" data-action="delete-file" data-group-id="${escapeHtml(g.id)}" data-file-id="${escapeHtml(f.id)}" title="${escapeHtml(delTitle)}">删除</button>
              </div>
            </div>
            <div class="file-row-sub">
              <span class="file-dir" title="${escapeHtml(f.path)}（目录层级：${depth} 层）">${escapeHtml(f.dir)}</span>
              <span class="file-times">
                <span class="file-mtime">修改 ${formatTime(f.modTime)}</span>
                ${ctimeStr ? `<span class="file-mtime">${ctimeStr}</span>` : ''}
              </span>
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
              dupCount > 0
                ? `<button class="btn btn-danger-outline btn-xs" data-action="delete-group-duplicates" data-group-id="${escapeHtml(g.id)}" data-dup-count="${dupCount}" title="${trashActive ? '保留建议保留文件，将其余重复文件全部移至回收站' : '⚠️ 保留建议保留文件，将其余重复文件全部永久删除'}">删除全部重复 (${dupCount})</button>`
                : ''
            }
            ${
              dupCount > 0
                ? `<button class="btn btn-link-accent btn-xs" data-action="convert-group-symlinks" data-group-id="${escapeHtml(g.id)}" title="${trashActive ? '将非保留源文件移至回收站并全部替换为软链接' : '⚠️ 将永久删除非保留源文件并全部替换为软链接'}">全部转为软链接</button>`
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
  }

  // --- Dynamic Incremental Rendering (Handles 10,000+ groups smoothly) ---
  function appendNextBatch(task) {
    const container = $('groups-container');
    const total = state.filteredGroups.length;
    if (state.renderedCount >= total) {
      updateLoadMoreUI(total);
      return;
    }

    const end = Math.min(total, state.renderedCount + PAGE_SIZE);
    const slice = state.filteredGroups.slice(state.renderedCount, end);
    const tpl = document.createElement('template');
    tpl.innerHTML = slice.map((g) => buildGroupCardHtml(g, task.folders || [])).join('');
    container.appendChild(tpl.content);
    state.renderedCount = end;
    updateLoadMoreUI(total);
  }

  function updateLoadMoreUI(total) {
    const bar = $('groups-result-bar');
    const sentinel = $('load-more-sentinel');
    const text = $('load-more-text');

    if (total > 0) {
      bar.textContent = `共匹配 ${total.toLocaleString('zh-CN')} 个重复分组（当前已动态加载 ${state.renderedCount.toLocaleString('zh-CN')} 组）`;
      bar.classList.remove('hidden');
    } else {
      bar.classList.add('hidden');
    }

    if (state.renderedCount < total) {
      text.textContent = `已加载 ${state.renderedCount} / ${total} 组，向下滚动自动加载更多`;
      sentinel.classList.remove('hidden');
    } else {
      sentinel.classList.add('hidden');
    }
  }

  function setupInfiniteScroll() {
    if (state.observer) state.observer.disconnect();
    const sentinel = $('load-more-sentinel');
    if (!('IntersectionObserver' in window) || !sentinel) return;
    state.observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          const task = getSelectedTask();
          if (task && state.renderedCount < state.filteredGroups.length) {
            appendNextBatch(task);
          }
        }
      },
      { root: null, rootMargin: '260px' }
    );
    state.observer.observe(sentinel);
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

    const errEl = $('task-error-banner');
    if (task.error) {
      errEl.textContent = `扫描出错：${task.error}`;
      errEl.classList.remove('hidden');
    } else {
      errEl.classList.add('hidden');
    }

    const verifyEl = $('verify-banner');
    if (task.progress?.lastVerifySummary) {
      verifyEl.textContent = `上次存在性检查（${formatTime(task.progress.lastVerifiedAt)}）：${task.progress.lastVerifySummary}`;
      verifyEl.classList.remove('hidden');
    } else {
      verifyEl.classList.add('hidden');
    }

    populateExtFilter(task);
    updateFilterBadge();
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
    state.renderedCount = 0;
    state.filteredGroups = [];
    container.innerHTML = '';

    if (groups.length === 0) {
      $('groups-result-bar').classList.add('hidden');
      $('load-more-sentinel').classList.add('hidden');
      let msg = '点击上方“开始扫描”查找重复文件。';
      if (task.status === 'scanning') msg = '正在高速扫描中，请稍候...';
      else if (task.status === 'completed') msg = '太棒了，当前任务已无重复文件！';
      else if (task.status === 'stopped') msg = '扫描已停止，可随时重新开始。';
      container.innerHTML = `<div class="card" style="padding:36px 18px;text-align:center;color:var(--text-secondary);">${msg}</div>`;
      return;
    }

    state.filteredGroups = computeFilteredAndSortedGroups(task);

    if (state.filteredGroups.length === 0) {
      $('groups-result-bar').classList.add('hidden');
      $('load-more-sentinel').classList.add('hidden');
      container.innerHTML = `<div class="card" style="padding:28px 18px;text-align:center;color:var(--text-secondary);">没有符合当前搜索或筛选条件的重复分组</div>`;
      return;
    }

    appendNextBatch(task);
  }

  // --- Modals ---
  function openModal(id) {
    $(id).classList.remove('hidden');
  }

  function closeModal(id) {
    $(id).classList.add('hidden');
  }

  function promptPermanentFallback(errMsg, retryFn) {
    state.pendingPermanentAction = retryFn;
    $('perm-confirm-msg').textContent = `${errMsg}。当前文件无法移入回收站，是否改为永久删除？（此操作不可恢复）`;
    openModal('modal-perm-confirm');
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
        if (ev.type === 'settings_updated' && ev.data) {
          state.info.settings = ev.data;
          renderTrashUI();
          const cur = getSelectedTask();
          if (cur) renderGroups(cur);
        } else if (ev.type === 'task_created' || ev.type === 'task_updated') {
          if (ev.data) {
            const prevVer = state.lastTaskVersions.get(ev.data.id);
            if (ev.type === 'task_updated' && prevVer && ev.data.updatedAt && ev.data.updatedAt <= prevVer) {
              return;
            }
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
  }

  // --- Destructive Action Runners (with TRASH_FAILED fallback) ---
  async function execDeleteFile(taskId, groupId, fileId, forcePermanent = false) {
    try {
      const resp = await api(`/api/tasks/${taskId}/delete-file`, 'POST', {
        groupId,
        fileId,
        forcePermanent,
      });
      upsertTask(resp.task);
      renderTaskList();
      renderTaskDetail();
      showToast(resp.meta?.message || '文件已删除', resp.meta?.usedTrash ? 'success' : 'warning');
    } catch (err) {
      if (err.code === 'TRASH_FAILED' && !forcePermanent) {
        promptPermanentFallback(err.message, () => execDeleteFile(taskId, groupId, fileId, true));
      } else {
        showToast(err.message, 'error');
      }
    }
  }

  async function execDeleteGroupDuplicates(taskId, groupId, forcePermanent = false) {
    try {
      const resp = await api(`/api/tasks/${taskId}/delete-group-duplicates`, 'POST', {
        groupId,
        forcePermanent,
      });
      upsertTask(resp.task);
      renderTaskList();
      renderTaskDetail();
      showToast(resp.meta?.message || '已删除本组全部重复文件', resp.meta?.usedTrash ? 'success' : 'warning');
    } catch (err) {
      if (err.code === 'TRASH_FAILED' && !forcePermanent) {
        promptPermanentFallback(err.message, () => execDeleteGroupDuplicates(taskId, groupId, true));
      } else {
        showToast(err.message, 'error');
      }
    }
  }

  async function execConvertSymlink(taskId, groupId, fileId, forcePermanent = false) {
    try {
      const resp = await api(`/api/tasks/${taskId}/symlink/convert`, 'POST', {
        groupId,
        fileId,
        forcePermanent,
      });
      upsertTask(resp.task);
      renderTaskList();
      renderTaskDetail();
      showToast(resp.meta?.message || '已转换为软链接', 'success');
    } catch (err) {
      if (err.code === 'TRASH_FAILED' && !forcePermanent) {
        promptPermanentFallback(err.message, () => execConvertSymlink(taskId, groupId, fileId, true));
      } else {
        showToast(err.message, 'error');
      }
    }
  }

  async function execConvertGroupSymlinks(taskId, groupId, forcePermanent = false) {
    try {
      const resp = await api(`/api/tasks/${taskId}/symlink/convert-group`, 'POST', {
        groupId,
        forcePermanent,
      });
      upsertTask(resp.task);
      renderTaskList();
      renderTaskDetail();
      showToast(resp.meta?.message || '已将该组所有非保留文件转换为软链接', 'success');
    } catch (err) {
      if (err.code === 'TRASH_FAILED' && !forcePermanent) {
        promptPermanentFallback(err.message, () => execConvertGroupSymlinks(taskId, groupId, true));
      } else {
        showToast(err.message, 'error');
      }
    }
  }

  function resetFilters() {
    state.filterText = '';
    state.filterExt = '';
    state.filterDepth = '';
    state.filterTimeField = 'modTime';
    state.filterTimeStart = '';
    state.filterTimeEnd = '';
    $('filter-input').value = '';
    $('filter-ext').value = '';
    $('filter-depth').value = '';
    $('filter-time-field').value = 'modTime';
    $('filter-time-start').value = '';
    $('filter-time-end').value = '';
    updateFilterBadge();
  }

  // --- Event Bindings ---
  function bindEvents() {
    document.querySelectorAll('.theme-btn').forEach((btn) => {
      btn.addEventListener('click', () => applyTheme(btn.dataset.mode));
    });

    $('chk-prefer-trash').addEventListener('change', async (e) => {
      const preferTrash = e.target.checked;
      try {
        const res = await api('/api/settings', 'PATCH', { preferTrash });
        state.info.settings = res.settings;
        state.info.trashSupported = res.trashSupported;
        state.info.trashReason = res.trashReason;
        renderTrashUI();
        const cur = getSelectedTask();
        if (cur) renderGroups(cur);
        showToast(preferTrash ? '已启用：优先放入回收站' : '已关闭回收站：后续删除将永久删除文件', preferTrash ? 'success' : 'warning');
      } catch (err) {
        e.target.checked = !preferTrash;
        showToast(err.message, 'error');
      }
    });

    $('btn-restart-server').addEventListener('click', (e) => {
      requireSecondClick(e.currentTarget, 'sys-restart', '确认重启?', async () => {
        try {
          if (state.eventSource) state.eventSource.close();
          await api('/api/system/restart', 'POST');
        } catch (_) {}
        const overlay = $('lifecycle-overlay');
        $('lifecycle-title').textContent = '正在重启服务...';
        $('lifecycle-desc').textContent = '服务重启完成后页面将自动重新连接，请稍候。';
        $('lifecycle-countdown').classList.add('hidden');
        overlay.classList.remove('hidden');

        const poll = setInterval(async () => {
          try {
            const res = await fetch('/api/info', { cache: 'no-store' });
            if (res.ok) {
              clearInterval(poll);
              window.location.reload();
            }
          } catch (_) {}
        }, 600);
      });
    });

    $('btn-shutdown-server').addEventListener('click', (e) => {
      requireSecondClick(e.currentTarget, 'sys-shutdown', '确认关闭服务?', async () => {
        try {
          if (state.eventSource) state.eventSource.close();
          await api('/api/system/shutdown', 'POST');
        } catch (_) {}
        const overlay = $('lifecycle-overlay');
        const titleEl = $('lifecycle-title');
        const descEl = $('lifecycle-desc');
        const cdEl = $('lifecycle-countdown');

        let remain = 10;
        titleEl.textContent = '服务已关闭';
        descEl.textContent = '本标签页将在倒计时结束后自动关闭。';
        cdEl.textContent = `${remain}s`;
        cdEl.classList.remove('hidden');
        overlay.classList.remove('hidden');

        const timer = setInterval(() => {
          remain--;
          if (remain > 0) {
            cdEl.textContent = `${remain}s`;
          } else {
            clearInterval(timer);
            cdEl.textContent = '0s';
            try {
              window.open('', '_self');
              window.close();
            } catch (_) {}
            setTimeout(() => {
              descEl.textContent = '服务已安全停止。如浏览器拦截了自动关闭标签页，请手动关闭此页面。';
            }, 350);
          }
        }, 1000);
      });
    });

    $('btn-confirm-permanent').addEventListener('click', () => {
      const fn = state.pendingPermanentAction;
      state.pendingPermanentAction = null;
      closeModal('modal-perm-confirm');
      if (fn) fn();
    });

    $('btn-drawer-toggle').addEventListener('click', () => setDrawer(true));
    $('btn-drawer-close').addEventListener('click', () => setDrawer(false));
    $('drawer-backdrop').addEventListener('click', () => setDrawer(false));

    ['btn-new-task-top', 'btn-new-task-side', 'btn-new-task-empty'].forEach((id) => {
      $(id).addEventListener('click', openCreateModal);
    });

    document.querySelectorAll('.modal-close').forEach((btn) => {
      btn.addEventListener('click', () => closeModal(btn.dataset.close));
    });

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

    $('task-list').addEventListener('click', (e) => {
      const item = e.target.closest('.task-item');
      if (!item) return;
      state.selectedTaskId = item.dataset.taskId;
      resetFilters();
      setDrawer(false);
      renderTaskList();
      renderTaskDetail();
    });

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

    $('btn-export-task').addEventListener('click', () => {
      const task = getSelectedTask();
      if (!task) return;
      window.location.href = `/api/tasks/${encodeURIComponent(task.id)}/export`;
      showToast('正在下载任务结果文件...', 'info');
    });

    $('btn-import-tasks').addEventListener('click', () => {
      $('input-import-files').value = '';
      $('input-import-files').click();
    });

    $('input-import-files').addEventListener('change', async (e) => {
      const files = Array.from(e.target.files || []);
      if (files.length === 0) return;
      const fd = new FormData();
      files.forEach((f) => fd.append('files', f));
      try {
        const res = await fetch('/api/tasks/import', { method: 'POST', body: fd });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) throw new Error(data.error || '导入失败');
        (data.imported || []).forEach((t) => upsertTask(t));
        if (data.imported && data.imported.length > 0) {
          state.selectedTaskId = data.imported[0].id;
        }
        renderTaskList();
        renderTaskDetail();
        setDrawer(false);
        const warn = data.skipped && data.skipped.length > 0 ? `（跳过 ${data.skipped.length} 项）` : '';
        showToast(`成功导入 ${data.count} 个任务结果${warn}`, 'success');
      } catch (err) {
        showToast(err.message, 'error');
      }
    });

    $('btn-batch-export').addEventListener('click', () => {
      if (state.tasks.length === 0) {
        showToast('当前没有可备份的任务', 'warning');
        return;
      }
      const listEl = $('batch-export-list');
      listEl.innerHTML = state.tasks
        .map(
          (t) => `
          <div class="batch-export-item">
            <label>
              <input type="checkbox" class="batch-export-chk" value="${escapeHtml(t.id)}" checked />
              <span title="${escapeHtml(t.name)}">${escapeHtml(t.name)}</span>
            </label>
            <span class="pill pill-muted">${t.progress?.duplicateGroups ?? (t.groups?.length || 0)} 组</span>
          </div>
        `
        )
        .join('');
      openModal('modal-batch-export');
    });

    $('btn-batch-select-all').addEventListener('click', () => {
      document.querySelectorAll('.batch-export-chk').forEach((c) => (c.checked = true));
    });
    $('btn-batch-select-none').addEventListener('click', () => {
      document.querySelectorAll('.batch-export-chk').forEach((c) => (c.checked = false));
    });

    $('btn-confirm-batch-export').addEventListener('click', async () => {
      const ids = Array.from(document.querySelectorAll('.batch-export-chk:checked')).map((c) => c.value);
      if (ids.length === 0) {
        showToast('请至少勾选一个任务', 'warning');
        return;
      }
      const btn = $('btn-confirm-batch-export');
      btn.disabled = true;
      try {
        const res = await fetch('/api/tasks/export-batch', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ taskIds: ids }),
        });
        if (!res.ok) {
          const errData = await res.json().catch(() => ({}));
          throw new Error(errData.error || '导出失败');
        }
        const blob = await res.blob();
        const disp = res.headers.get('Content-Disposition') || '';
        const match = disp.match(/filename\*=UTF-8''([^;]+)/i) || disp.match(/filename="([^"]+)"/i);
        const filename = match ? decodeURIComponent(match[1]) : 'DuplicateChecker_backup.zip';
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        a.remove();
        URL.revokeObjectURL(url);
        closeModal('modal-batch-export');
        showToast(`已导出 ${ids.length} 个任务备份 (${filename})`, 'success');
      } catch (err) {
        showToast(err.message, 'error');
      } finally {
        btn.disabled = false;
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

    // Search, Sort, Advanced Filters & Dynamic Load More
    let searchTimer = null;
    $('filter-input').addEventListener('input', (e) => {
      state.filterText = e.target.value;
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => {
        const task = getSelectedTask();
        if (task) renderGroups(task);
      }, 120);
    });

    $('sort-field').addEventListener('change', (e) => {
      state.sortField = e.target.value;
      const task = getSelectedTask();
      if (task) renderGroups(task);
    });

    $('btn-sort-dir').addEventListener('click', () => {
      state.sortDir = state.sortDir === 'desc' ? 'asc' : 'desc';
      $('btn-sort-dir').textContent = state.sortDir === 'desc' ? '倒序 ↓' : '正序 ↑';
      const task = getSelectedTask();
      if (task) renderGroups(task);
    });

    $('btn-toggle-filters').addEventListener('click', () => {
      $('advanced-filter-panel').classList.toggle('hidden');
    });

    const onFilterChange = () => {
      state.filterExt = $('filter-ext').value;
      state.filterDepth = $('filter-depth').value;
      state.filterTimeField = $('filter-time-field').value;
      state.filterTimeStart = $('filter-time-start').value;
      state.filterTimeEnd = $('filter-time-end').value;
      updateFilterBadge();
      const task = getSelectedTask();
      if (task) renderGroups(task);
    };
    ['filter-ext', 'filter-depth', 'filter-time-field', 'filter-time-start', 'filter-time-end'].forEach((id) => {
      $(id).addEventListener('change', onFilterChange);
    });

    $('btn-reset-filters').addEventListener('click', () => {
      resetFilters();
      const task = getSelectedTask();
      if (task) renderGroups(task);
    });

    $('btn-load-more').addEventListener('click', () => {
      const task = getSelectedTask();
      if (task) appendNextBatch(task);
    });

    $('btn-collapse-all').addEventListener('click', () => {
      const task = getSelectedTask();
      if (!task) return;
      (task.groups || []).forEach((g) => state.collapsedGroups.add(g.id));
      document.querySelectorAll('.group-card').forEach((card) => card.classList.add('collapsed'));
    });

    $('btn-expand-all').addEventListener('click', () => {
      const task = getSelectedTask();
      if (!task) return;
      (task.groups || []).forEach((g) => state.collapsedGroups.delete(g.id));
      document.querySelectorAll('.group-card').forEach((card) => card.classList.remove('collapsed'));
    });

    // Delegated group & file actions
    $('groups-container').addEventListener('click', async (e) => {
      const target = e.target.closest('[data-action]');
      if (!target) return;
      const action = target.dataset.action;
      const task = getSelectedTask();
      if (!task) return;
      const trashActive = willUseTrash();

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
        const confirmLabel = trashActive ? '确认移至回收站?' : '⚠️ 将永久删除! 确认?';
        requireSecondClick(target, `del-file-${fid}`, confirmLabel, () => {
          const row = target.closest('.file-row');
          if (row) {
            row.style.opacity = '0.45';
            row.style.pointerEvents = 'none';
          }
          execDeleteFile(task.id, gid, fid, !trashActive);
        });
        return;
      }

      if (action === 'delete-group-duplicates') {
        const gid = target.dataset.groupId;
        const cnt = target.dataset.dupCount || '';
        const confirmLabel = trashActive ? `确认移入回收站 (${cnt}个)?` : `⚠️ 永久删除全部 ${cnt} 个?`;
        requireSecondClick(target, `del-grp-dups-${gid}`, confirmLabel, () => {
          const card = target.closest('.group-card');
          if (card) {
            card.style.opacity = '0.5';
            card.style.pointerEvents = 'none';
          }
          execDeleteGroupDuplicates(task.id, gid, !trashActive);
        });
        return;
      }

      if (action === 'convert-symlink') {
        const gid = target.dataset.groupId;
        const fid = target.dataset.fileId;
        const confirmLabel = trashActive ? '确认移入回收站并转链接?' : '⚠️ 源文件将永久删除! 确认?';
        requireSecondClick(target, `sym-file-${fid}`, confirmLabel, () => {
          execConvertSymlink(task.id, gid, fid, !trashActive);
        });
        return;
      }

      if (action === 'convert-group-symlinks') {
        const gid = target.dataset.groupId;
        const confirmLabel = trashActive ? '确认全部移入回收站并转链接?' : '⚠️ 源文件将永久删除! 确认?';
        requireSecondClick(target, `sym-grp-${gid}`, confirmLabel, () => {
          execConvertGroupSymlinks(task.id, gid, !trashActive);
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
            renderTaskList();
            renderTaskDetail();
            showToast('软链接已移除', 'info');
          } catch (err) {
            showToast(err.message, 'error');
          }
        });
      }
    });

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
    setupInfiniteScroll();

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
      renderTrashUI();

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
