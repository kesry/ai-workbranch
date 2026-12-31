(function () {
  'use strict';

  var state = null;
  var settingsLoaded = false;
  var settingsProject = null;
  var currentLogProject = null;
  var versionSelection = {};
  var projectListEditing = false;
  var pollTimer = null;
  var toastTimer = null;
  var themeMode = 'auto';
  var themeMedia = null;
  var modalStack = [];
  var modalLastFocus = {};
  var confirmResolver = null;

  function $(id) { return document.getElementById(id); }

  function esc(v) {
    return String(v == null ? '' : v).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  function fmtBytes(n) {
    if (n == null) return '—';
    if (n < 1024) return n + ' B';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    if (n < 1024 * 1024 * 1024) return (n / 1024 / 1024).toFixed(1) + ' MB';
    return (n / 1024 / 1024 / 1024).toFixed(2) + ' GB';
  }

  function fmtTime(iso) {
    if (!iso) return '—';
    var d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    return d.toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false });
  }

  function webuiURL() {
    if (state && state.settings && state.settings.webui_base_url) {
      return state.settings.webui_base_url.replace(/\/$/, '') + '/';
    }
    var host = location.hostname;
    if (host.indexOf(':') >= 0 && host.charAt(0) !== '[') host = '[' + host + ']';
    return location.protocol + '//' + host + ':48988/';
  }

  function toast(msg, isError) {
    var el = $('toast');
    el.textContent = msg;
    el.className = 'toast' + (isError ? ' error' : '');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { el.classList.add('hidden'); }, 4000);
  }

  function applyTheme() {
    var dark = themeMode === 'dark' || (themeMode === 'auto' && themeMedia && themeMedia.matches);
    document.documentElement.dataset.theme = dark ? 'dark' : 'light';
    document.documentElement.dataset.themeMode = themeMode;
    var label = themeMode === 'auto' ? '主题：跟随系统' : (themeMode === 'dark' ? '主题：暗色' : '主题：亮色');
    var icon = themeIcon(themeMode);
    ['themeToggle', 'loginThemeToggle'].forEach(function (id) {
      var el = $(id);
      if (!el) return;
      el.innerHTML = icon;
      el.title = label;
      el.setAttribute('aria-label', label);
    });
  }

  function themeIcon(mode) {
    if (mode === 'light') {
      return '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="4" fill="none" stroke="currentColor" stroke-width="2"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9L17 7M7 17l-2.1 2.1" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
    }
    if (mode === 'dark') {
      return '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 15.5A8.5 8.5 0 0 1 8.5 4 8.5 8.5 0 1 0 20 15.5z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
    }
    return '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" stroke-width="2"/><path d="M12 3a9 9 0 0 0 0 18z" fill="currentColor"/></svg>';
  }

  function initTheme() {
    try {
      var saved = localStorage.getItem('aiwg-theme') || 'auto';
      if (/^(auto|light|dark)$/.test(saved)) themeMode = saved;
    } catch (e) { /* ignore */ }
    if (window.matchMedia) {
      themeMedia = window.matchMedia('(prefers-color-scheme: dark)');
      if (themeMedia.addEventListener) themeMedia.addEventListener('change', applyTheme);
      else if (themeMedia.addListener) themeMedia.addListener(applyTheme);
    }
    applyTheme();
  }

  function cycleTheme() {
    themeMode = themeMode === 'auto' ? 'light' : (themeMode === 'light' ? 'dark' : 'auto');
    try { localStorage.setItem('aiwg-theme', themeMode); } catch (e) { /* ignore */ }
    applyTheme();
  }

  function openModal(id, focusSelector) {
    var el = $(id);
    if (!el || !el.classList.contains('hidden')) return;
    modalLastFocus[id] = document.activeElement;
    el.classList.remove('hidden');
    modalStack.push(id);
    document.body.classList.add('modal-open');
    var focusEl = focusSelector ? el.querySelector(focusSelector) : el.querySelector('input,textarea,select,button');
    if (focusEl) setTimeout(function () { try { focusEl.focus(); } catch (e) {} }, 0);
  }

  function closeModal(id) {
    if (id === 'confirmModal') {
      settleConfirm(false);
      return;
    }
    var el = $(id);
    if (!el) return;
    el.classList.add('hidden');
    modalStack = modalStack.filter(function (x) { return x !== id; });
    if (!modalStack.length) document.body.classList.remove('modal-open');
    var prev = modalLastFocus[id];
    if (prev && prev.focus) { try { prev.focus(); } catch (e) {} }
    delete modalLastFocus[id];
  }

  function settleConfirm(value) {
    var resolver = confirmResolver;
    confirmResolver = null;
    var el = $('confirmModal');
    if (el) el.classList.add('hidden');
    modalStack = modalStack.filter(function (x) { return x !== 'confirmModal'; });
    if (!modalStack.length) document.body.classList.remove('modal-open');
    var prev = modalLastFocus['confirmModal'];
    if (prev && prev.focus) { try { prev.focus(); } catch (e) {} }
    delete modalLastFocus['confirmModal'];
    if (resolver) resolver(value);
  }

  function uiConfirm(message, options) {
    options = options || {};
    return new Promise(function (resolve) {
      confirmResolver = resolve;
      $('confirmTitle').textContent = options.title || '确认';
      $('confirmMessage').textContent = message;
      $('confirmOk').textContent = options.okText || '确认';
      $('confirmOk').className = 'btn ' + (options.danger ? 'danger' : 'primary');
      openModal('confirmModal', '#confirmOk');
    });
  }

  function api(path, options) {
    options = options || {};
    options.credentials = 'same-origin';
    options.headers = Object.assign({ 'Content-Type': 'application/json' }, options.headers || {});
    return fetch(path, options).then(function (resp) {
      if (resp.status === 401 && path !== '/api/login') {
        showLogin();
        throw new Error('未登录');
      }
      return resp.text().then(function (text) {
        var data = {};
        try { data = text ? JSON.parse(text) : {}; } catch (e) { data = { raw: text }; }
        if (!resp.ok) throw new Error(data.error || ('请求失败: HTTP ' + resp.status));
        return data;
      });
    });
  }

  function showLogin() {
    stopPolling();
    $('appView').classList.add('hidden');
    $('loginView').classList.remove('hidden');
    var input = $('loginPassword');
    if (input) input.focus();
  }

  function showApp() {
    $('loginView').classList.add('hidden');
    $('appView').classList.remove('hidden');
    startPolling();
  }

  function startPolling() {
    stopPolling();
    pollTimer = setInterval(loadState, 3000);
  }

  function stopPolling() {
    if (pollTimer) { clearInterval(pollTimer); pollTimer = null; }
  }

  function loadState() {
    return api('/api/state').then(function (data) {
      state = data;
      showApp();
      render();
    }).catch(function (err) {
      if (err.message !== '未登录') console.error(err);
    });
  }

  function render() {
    if (!state) return;
    $('versionLine').textContent = '网关 ' + (state.version || 'dev') + ' · ' + (state.timezone || 'Asia/Shanghai');
    $('backupDir').textContent = state.backups_dir || state.data_dir + '/backups';
    var webuiOpen = !!(state.settings && state.settings.webui_enabled);
    $('webuiStatus').textContent = webuiOpen ? '已打开' : '已关闭';
    $('webuiToggle').checked = webuiOpen;
    renderVPNStatus();
    renderProjects();
    renderBackups();
    if (!settingsLoaded) {
      renderSettings();
      settingsLoaded = true;
    }
  }

  var statusLabels = {
    not_installed: '未安装',
    running: '运行中',
    stopped: '已停止',
    crashed: '异常退出',
    installing: '安装中',
    updating: '更新中',
    removing: '移除中'
  };

  function renderProjects() {
    var list = $('projectList');
    if (projectListEditing) return;
    var projects = state.projects || [];
    if (!projects.length) {
      list.innerHTML = '<div class="empty">没有可部署的项目</div>';
      return;
    }
    list.innerHTML = projects.map(function (p) {
      var status = p.status || 'stopped';
      var pillClass = status;
      var label = statusLabels[status] || status;
      if (status === 'running' && !p.healthy) label = '运行中（未就绪）';
      var isCurrent = state.settings && state.settings.webui_project === p.id;
      var parts = [];
      parts.push('<div class="card">');
      parts.push('<div class="card-head"><div><div class="card-title">' + esc(p.name) + '</div>' +
        '<div class="card-repo"><a href="' + esc(p.repo_url) + '" target="_blank" rel="noopener">' + esc(p.repo) + '</a>' +
        (p.custom_repo ? ' <span class="badge">自定义仓库</span>' : '') +
        '</div></div>' +
        '<span class="pill ' + esc(pillClass) + '">' + esc(label) + '</span></div>');
      parts.push('<div class="card-desc">' + esc(p.description) + '</div>');
      parts.push('<div class="meta-row"><span class="path">' + esc(p.subpath) + '/</span>' +
        '<span>·</span><span>端口 ' + esc(p.port) + '</span>');
      if (p.installed) {
        parts.push('<span>·</span><span>已安装 <b>' + esc(p.version) + '</b></span>');
        if (p.latest_version) {
          parts.push('<span>·</span><span>最新 <b>' + esc(p.latest_version) + '</b></span>');
        }
      } else if (p.latest_version) {
        parts.push('<span>·</span><span>最新 <b>' + esc(p.latest_version) + '</b></span>');
      }
      if (p.update_available) {
        parts.push('<span class="badge update">有新版本 ' + esc(p.latest_version) + '</span>');
      }
      if (p.version_locked) {
        parts.push('<span class="badge">已锁定版本</span>');
      }
      parts.push('</div>');
      if (p.busy) {
        parts.push('<div class="progress">' + esc(p.progress || '处理中…') + '</div>');
      }
      if (p.last_error) {
        parts.push('<div class="error-line">' + esc(p.last_error) + '</div>');
      }
      if (p.check_error) {
        parts.push('<div class="error-line">检查更新失败：' + esc(p.check_error) + '</div>');
      }
      var versionList = (p.versions || []).slice();
      var addVersion = function (v) {
        if (v && versionList.indexOf(v) < 0) versionList.push(v);
      };
      addVersion(p.latest_version);
      addVersion(p.version);
      var selectedVersion = versionSelection[p.id];
      if (!selectedVersion || versionList.indexOf(selectedVersion) < 0) {
        selectedVersion = p.installed ? (p.version || '') : (p.latest_version || versionList[0] || '');
      }
      if (!versionList.length) versionList = [''];
      var versionOptions = versionList.map(function (v) {
        return '<option value="' + esc(v) + '"' + (v === selectedVersion ? ' selected' : '') + '>' +
          (v ? esc(v) : '最新版本') + '</option>';
      }).join('');
      var versionChanged = !p.installed || selectedVersion !== (p.version || '');
      var sameVersion = p.installed && selectedVersion === (p.version || '');
      parts.push('<div class="card-controls">');
      parts.push('<div class="control-row version-row">' +
        '<span class="control-label">版本</span>' +
        '<select data-version-select="' + esc(p.id) + '"' + (p.busy ? ' disabled' : '') + '>' + versionOptions + '</select>' +
        '<label class="check-inline"><input type="checkbox" data-version-lock="' + esc(p.id) + '"' +
        (p.version_locked ? ' checked' : '') + (p.busy ? ' disabled' : '') + '> 锁定版本</label>' +
        '<button class="btn' + (versionChanged ? ' primary' : '') + '" data-action="install-version" data-id="' + esc(p.id) + '"' +
        (p.busy ? ' disabled' : '') + '>' + (p.installed ? (sameVersion ? '重新安装' : '切换版本') : '安装所选版本') + '</button>' +
        '</div>');
      if (p.installed) {
        parts.push('<div class="control-row ui-row">' +
          '<span class="control-label">当前</span>' +
          '<label class="radio-inline" title="设为当前 UI">' +
          '<input type="radio" name="webuiProject" value="' + esc(p.id) + '"' + (isCurrent ? ' checked' : '') + '>' +
          '<span>UI</span></label>' +
          (isCurrent ? '<a class="btn" href="/webui/open" target="_blank" rel="noopener">访问UI</a>' : '') +
          '</div>');
      }
      parts.push('</div>');
      parts.push('<div class="card-actions">');
      if (p.busy) {
        parts.push('<button class="btn" disabled>处理中…</button>');
      } else if (!p.installed) {
        parts.push('<button class="btn" data-action="settings" data-id="' + esc(p.id) + '">设置</button>');
      } else {
        if (p.update_available && !p.version_locked) {
          parts.push('<button class="btn primary" data-action="update" data-id="' + esc(p.id) + '">更新到 ' + esc(p.latest_version) + '</button>');
        }
        parts.push('<button class="btn" data-action="restart" data-id="' + esc(p.id) + '">重启</button>');
        if (p.running) {
          parts.push('<button class="btn" data-action="stop" data-id="' + esc(p.id) + '">停止</button>');
        } else {
          parts.push('<button class="btn" data-action="start" data-id="' + esc(p.id) + '">启动</button>');
        }
        parts.push('<button class="btn" data-action="logs" data-id="' + esc(p.id) + '">日志</button>');
        parts.push('<button class="btn" data-action="settings" data-id="' + esc(p.id) + '">设置</button>');
        parts.push('<button class="btn danger" data-action="remove" data-id="' + esc(p.id) + '">移除</button>');
      }
      parts.push('</div>');
      parts.push('</div>');
      return parts.join('');
    }).join('');
  }

  function renderBackups() {
    var tbody = $('backupList');
    var backups = state.backups || [];
    if (!backups.length) {
      tbody.innerHTML = '<tr><td colspan="5" class="empty">还没有备份</td></tr>';
      return;
    }
    tbody.innerHTML = backups.map(function (b) {
      return '<tr>' +
        '<td>' + esc(b.name) + '</td>' +
        '<td>' + esc(b.project) + '</td>' +
        '<td>' + esc(b.date) + '</td>' +
        '<td>' + esc(fmtBytes(b.size)) + '</td>' +
        '<td><a class="btn" href="/api/backups/download?name=' + encodeURIComponent(b.name) + '">下载</a> ' +
        '<button class="btn danger" data-backup-delete="' + esc(b.name) + '">删除</button></td>' +
        '</tr>';
    }).join('');
  }

  function renderSettings() {
    var s = state.settings || {};
    $('proxyPrefix').value = s.github_proxy_prefix || '';
    $('autoUpdate').checked = !!s.auto_update;
    $('backupTime').value = s.backup_time || '03:00';
    $('backupRetention').value = s.backup_retention_days || 7;
    $('checkInterval').value = s.update_check_interval_hours || 6;
    $('webuiIdle').value = s.webui_idle_minutes == null ? 3 : s.webui_idle_minutes;
    $('webuiBaseUrl').value = s.webui_base_url || '';
    $('intranetEnabled').checked = !!s.intranet_enabled;
    $('zerotierEnabled').checked = !!s.zerotier_enabled;
    $('zerotierNetwork').value = s.zerotier_network || '';
    $('tailscaleEnabled').checked = !!s.tailscale_enabled;
    $('tailscaleAuthKey').value = '';
    $('tailscaleHostname').value = s.tailscale_hostname || '';
    $('tailscaleAuthKeyClear').checked = false;
    $('tailscaleAuthKeyHint').textContent = s.tailscale_authkey_set
      ? '当前已保存 Auth Key；留空表示保持当前值。'
      : '尚未设置 Auth Key；启用 Tailscale 时请填写。';
    var sel = $('webuiProject');
    var current = s.webui_project || '';
    sel.innerHTML = (state.projects || []).map(function (p) {
      return '<option value="' + esc(p.id) + '"' + (p.id === current ? ' selected' : '') + '>' + esc(p.name) + '</option>';
    }).join('');
  }

  function renderVPNStatus() {
    var box = $('vpnStatus');
    if (!box) return;
    var v = state.vpn || {};
    if (!v.enabled) {
      box.innerHTML = '<div class="vpn-item muted">内网穿透当前关闭</div>';
      return;
    }
    function line(name, svc) {
      svc = svc || {};
      var text = svc.enabled ? (svc.running ? '运行中' : '未运行') : '未启用';
      var detail = [];
      if (svc.state) detail.push(svc.state);
      if (svc.detail) detail.push('主机 ' + svc.detail);
      if (svc.network) detail.push('网络 ' + svc.network);
      if (svc.node_id) detail.push('节点 ' + svc.node_id);
      if (svc.ips && svc.ips.length) detail.push('IP ' + svc.ips.join(', '));
      var cls = 'vpn-item';
      if (svc.error) cls += ' vpn-error';
      return '<div class="' + cls + '"><b>' + esc(name) + '</b>：' + esc(text) +
        (detail.length ? ' · ' + esc(detail.join(' · ')) : '') +
        (svc.error ? ' · ' + esc(svc.error) : '') + '</div>';
    }
    box.innerHTML = line('ZeroTier', v.zerotier) + line('Tailscale', v.tailscale);
  }

  function projectAction(id, action) {
    if (action === 'logs') {
      openLogs(id);
      return;
    }
    if (action === 'settings') {
      openProjectSettings(id);
      return;
    }
    if (action === 'webui') {
      api('/api/webui/active', { method: 'POST', body: JSON.stringify({ project: id }) })
        .then(function () { toast('已设为当前 UI 项目'); loadState(); })
        .catch(function (err) { toast(err.message, true); });
      return;
    }
    if (action === 'remove') {
      uiConfirm('确定移除项目 ' + id + '？项目数据也会一并删除。', {
        title: '移除项目', okText: '移除', danger: true
      }).then(function (ok) { if (ok) doProjectAction(id, action); });
      return;
    }
    if (action === 'update') {
      uiConfirm('确定更新项目 ' + id + '？', {
        title: '更新项目', okText: '更新'
      }).then(function (ok) { if (ok) doProjectAction(id, action); });
      return;
    }
    doProjectAction(id, action);
  }

  function doProjectAction(id, action) {
    api('/api/projects/' + encodeURIComponent(id) + '/' + action, { method: 'POST', body: '{}' })
      .then(function () {
        toast('已提交：' + action);
        setTimeout(loadState, 500);
      })
      .catch(function (err) { toast(err.message, true); });
  }

  function installSelectedVersion(id) {
    var p = (state.projects || []).filter(function (item) { return item.id === id; })[0];
    if (!p) return;
    var sel = document.querySelector('select[data-version-select="' + id + '"]');
    var version = sel ? sel.value : '';
    var label = version || '最新版本';
    if (p.installed) {
      var same = version === p.version;
      uiConfirm(same ? '确定重新安装 ' + p.name + ' ' + label + '？项目会重启。' : '确定将 ' + p.name + ' 切换到 ' + label + '？项目会重启。', {
        title: same ? '重新安装' : '切换版本', okText: same ? '重新安装' : '切换'
      }).then(function (ok) { if (ok) doInstallVersion(id, version); });
    } else {
      doInstallVersion(id, version);
    }
  }

  function doInstallVersion(id, version) {
    api('/api/projects/' + encodeURIComponent(id) + '/install-version', {
      method: 'POST',
      body: JSON.stringify({ version: version })
    }).then(function () {
      delete versionSelection[id];
      toast('已提交：安装 ' + (version || '最新版本'));
      setTimeout(loadState, 500);
    }).catch(function (err) { toast(err.message, true); });
  }

  function openLogs(id) {
    currentLogProject = id;
    $('logTitle').textContent = id + ' 日志';
    $('logContent').textContent = '加载中…';
    openModal('logModal', '#logContent');
    loadLogs();
  }

  function loadLogs() {
    if (!currentLogProject) return;
    var id = currentLogProject;
    $('logContent').textContent = '加载中…';
    fetch('/api/projects/' + encodeURIComponent(id) + '/logs?bytes=131072', { credentials: 'same-origin' })
      .then(function (resp) {
        if (resp.status === 401) { showLogin(); throw new Error('未登录'); }
        if (!resp.ok) throw new Error('加载日志失败: HTTP ' + resp.status);
        return resp.text();
      })
      .then(function (text) {
        $('logContent').textContent = text || '（暂无日志）';
        var pre = $('logContent');
        pre.scrollTop = pre.scrollHeight;
      })
      .catch(function (err) { $('logContent').textContent = err.message; });
  }

  function openProjectSettings(id) {
    settingsProject = id;
    $('psTitle').textContent = id + ' 设置';
    $('psMsg').textContent = '';
    $('psRepo').value = '';
    $('psStart').value = '';
    openModal('projectSettingsModal', '#psRepo');
    api('/api/projects/' + encodeURIComponent(id) + '/settings')
      .then(function (data) {
        $('psRepo').value = data.repo || '';
        $('psRepo').placeholder = data.default_repo || 'owner/repo';
        $('psRepoHint').textContent = '留空使用默认仓库：' + (data.default_repo || '');
        $('psStart').value = data.start_command || '';
        $('psStart').placeholder = data.default_start_command || '留空使用默认命令';
        $('psStartHint').textContent = '可用环境变量：$APP_DIR、$PROJECT_DIR、$DATA_DIR、$PORT、$HOST。';
        $('psWebuiEnabled').checked = data.webui_enabled !== false;
        $('psWebuiBasicEnabled').checked = data.webui_basic_enabled === true;
        $('psWebuiBasicUser').value = data.webui_basic_user || '';
        $('psWebuiBasicPassword').value = '';
        $('psWebuiBasicHint').textContent = data.webui_basic_password_set
          ? '当前已设置密码；密码留空表示保持原密码。'
          : '尚未设置密码；启用时请填写密码。';
        var isMarvis = id === 'marvis-proxy';
        $('psMarvisRow').classList.toggle('hidden', !isMarvis);
        if (isMarvis) $('psMarvisQimei').value = data.marvis_qimei36 || '';
      })
      .catch(function (err) {
        $('psMsg').textContent = err.message;
      });
  }

  function saveProjectSettings(ev) {
    ev.preventDefault();
    if (!settingsProject) return;
    api('/api/projects/' + encodeURIComponent(settingsProject) + '/settings', {
      method: 'PUT',
      body: JSON.stringify({
        repo: $('psRepo').value.trim(),
        start_command: $('psStart').value,
        webui_enabled: $('psWebuiEnabled').checked,
        webui_basic_enabled: $('psWebuiBasicEnabled').checked,
        webui_basic_user: $('psWebuiBasicUser').value.trim(),
        webui_basic_password: $('psWebuiBasicPassword').value,
        marvis_qimei36: settingsProject === 'marvis-proxy' ? $('psMarvisQimei').value.trim() : undefined
      })
    }).then(function (data) {
      toast(data && data.qimei_restarting ? '已保存，marvis 正在重启' : '项目设置已保存');
      closeModal('projectSettingsModal');
      loadState();
    }).catch(function (err) {
      $('psMsg').textContent = err.message;
    });
  }

  function updateClock() {
    var now = new Date();
    try {
      $('clock').textContent = now.toLocaleString('zh-CN', {
        timeZone: 'Asia/Shanghai', hour12: false,
        month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit'
      });
    } catch (e) {
      $('clock').textContent = now.toLocaleString();
    }
  }

  function safeNext() {
    var params = new URLSearchParams(location.search);
    var next = params.get('next');
    if (!next) return '/';
    if (next.charAt(0) === '/' && next.charAt(1) !== '/' && next.indexOf('/api') !== 0) return next;
    try {
      var u = new URL(next, location.href);
      if (u.hostname === location.hostname && (u.protocol === 'http:' || u.protocol === 'https:')) {
        return u.href;
      }
    } catch (e) { /* ignore */ }
    return '/';
  }

  function bind() {
    $('themeToggle').addEventListener('click', cycleTheme);
    $('loginThemeToggle').addEventListener('click', cycleTheme);
    $('logRefresh').addEventListener('click', loadLogs);

    $('loginForm').addEventListener('submit', function (ev) {
      ev.preventDefault();
      var btn = $('loginBtn');
      btn.disabled = true;
      $('loginError').textContent = '';
      api('/api/login', {
        method: 'POST',
        body: JSON.stringify({ password: $('loginPassword').value })
      }).then(function () {
        btn.disabled = false;
        location.href = safeNext();
      }).catch(function (err) {
        btn.disabled = false;
        $('loginError').textContent = err.message;
      });
    });

    $('logoutBtn').addEventListener('click', function () {
      api('/api/logout', { method: 'POST', body: '{}' }).then(showLogin).catch(function () { showLogin(); });
    });

    function setWebUI(open) {
      if (state && state.settings) state.settings.webui_enabled = open;
      $('webuiToggle').checked = open;
      $('webuiStatus').textContent = open ? '已打开' : '已关闭';
      api(open ? '/api/webui/open' : '/api/webui/close', { method: 'POST', body: '{}' })
        .then(function () { toast(open ? 'UI 已打开' : 'UI 已关闭'); loadState(); })
        .catch(function (err) { toast(err.message, true); loadState(); });
    }
    $('webuiToggle').addEventListener('change', function () { setWebUI(this.checked); });

    document.querySelectorAll('.tab').forEach(function (btn) {
      btn.addEventListener('click', function () {
        document.querySelectorAll('.tab').forEach(function (b) { b.classList.remove('active'); });
        btn.classList.add('active');
        ['projects', 'backups', 'settings'].forEach(function (name) {
          $('tab-' + name).classList.toggle('hidden', name !== btn.dataset.tab);
        });
        if (btn.dataset.tab === 'settings') {
          settingsLoaded = false;
          if (state) renderSettings();
          settingsLoaded = true;
        }
      });
    });

    $('projectList').addEventListener('click', function (ev) {
      var btn = ev.target.closest('button[data-action]');
      if (!btn) return;
      if (btn.dataset.action === 'install-version') {
        installSelectedVersion(btn.dataset.id);
        return;
      }
      projectAction(btn.dataset.id, btn.dataset.action);
    });

    $('projectList').addEventListener('focusin', function (ev) {
      if (ev.target && ev.target.matches('select')) projectListEditing = true;
    });
    $('projectList').addEventListener('focusout', function (ev) {
      if (ev.target && ev.target.matches('select')) projectListEditing = false;
    });

    $('projectList').addEventListener('change', function (ev) {
      var input = ev.target.closest('input[type=radio][name=webuiProject]');
      if (input) {
        api('/api/webui/active', { method: 'POST', body: JSON.stringify({ project: input.value }) })
          .then(function () { toast('已设为当前 UI 项目'); loadState(); })
          .catch(function (err) { toast(err.message, true); loadState(); });
        return;
      }
      var select = ev.target.closest('select[data-version-select]');
      if (select) {
        versionSelection[select.dataset.versionSelect] = select.value;
        projectListEditing = false;
        renderProjects();
        return;
      }
      var lock = ev.target.closest('input[data-version-lock]');
      if (lock) {
        var locked = lock.checked;
        api('/api/projects/' + encodeURIComponent(lock.dataset.versionLock) + '/version-lock', {
          method: 'POST',
          body: JSON.stringify({ locked: locked })
        }).then(function () {
          toast(locked ? '已锁定版本' : '已取消版本锁定');
          loadState();
        }).catch(function (err) {
          toast(err.message, true);
          loadState();
        });
      }
    });

    $('backupList').addEventListener('click', function (ev) {
      var btn = ev.target.closest('button[data-backup-delete]');
      if (!btn) return;
      var name = btn.dataset.backupDelete;
      uiConfirm('确定删除备份 ' + name + '？', {
        title: '删除备份', okText: '删除', danger: true
      }).then(function (ok) {
        if (!ok) return;
        api('/api/backups/delete', { method: 'POST', body: JSON.stringify({ name: name }) })
          .then(function () { toast('已删除'); loadState(); })
          .catch(function (err) { toast(err.message, true); });
      });
    });

    $('checkUpdatesBtn').addEventListener('click', function () {
      api('/api/check-updates', { method: 'POST', body: '{}' })
        .then(function () { toast('正在检查更新…'); setTimeout(loadState, 2000); })
        .catch(function (err) { toast(err.message, true); });
    });

    $('backupAllBtn').addEventListener('click', function () {
      var btn = $('backupAllBtn');
      btn.disabled = true;
      api('/api/backups/run', { method: 'POST', body: '{}' })
        .then(function (data) {
          btn.disabled = false;
          toast('备份完成：' + ((data.names || []).join(', ') || '无已安装项目'));
          loadState();
        })
        .catch(function (err) { btn.disabled = false; toast(err.message, true); });
    });

    $('fillProxyBtn').addEventListener('click', function () {
      $('proxyPrefix').value = 'https://gh-proxy.com/';
    });

    $('settingsForm').addEventListener('submit', function (ev) {
      ev.preventDefault();
      var payload = {
        github_proxy_prefix: $('proxyPrefix').value.trim(),
        auto_update: $('autoUpdate').checked,
        backup_time: $('backupTime').value,
        backup_retention_days: parseInt($('backupRetention').value, 10),
        update_check_interval_hours: parseInt($('checkInterval').value, 10),
        webui_enabled: !!(state.settings && state.settings.webui_enabled),
        webui_project: $('webuiProject').value,
        webui_idle_minutes: parseInt($('webuiIdle').value, 10),
        webui_base_url: $('webuiBaseUrl').value.trim(),
        intranet_enabled: $('intranetEnabled').checked,
        zerotier_enabled: $('zerotierEnabled').checked,
        zerotier_network: $('zerotierNetwork').value.trim(),
        tailscale_enabled: $('tailscaleEnabled').checked,
        tailscale_authkey: $('tailscaleAuthKey').value.trim(),
        tailscale_authkey_clear: $('tailscaleAuthKeyClear').checked,
        tailscale_hostname: $('tailscaleHostname').value.trim()
      };
      api('/api/settings', { method: 'PUT', body: JSON.stringify(payload) })
        .then(function (saved) {
          state.settings = saved;
          $('settingsMsg').textContent = '已保存';
          toast('设置已保存');
          renderSettings();
          setTimeout(function () { $('settingsMsg').textContent = ''; }, 3000);
          if (saved.auto_update) setTimeout(loadState, 1500);
        })
        .catch(function (err) { toast(err.message, true); });
    });

    document.querySelectorAll('[data-close-modal]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        closeModal(btn.getAttribute('data-close-modal'));
      });
    });
    document.querySelectorAll('.modal').forEach(function (el) {
      el.addEventListener('mousedown', function (ev) {
        if (ev.target === el) closeModal(el.id);
      });
    });
    document.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape' && modalStack.length) {
        closeModal(modalStack[modalStack.length - 1]);
      }
    });
    $('confirmCancel').addEventListener('click', function () { settleConfirm(false); });
    $('confirmOk').addEventListener('click', function () { settleConfirm(true); });
    $('psForm').addEventListener('submit', saveProjectSettings);
  }

  function boot() {
    initTheme();
    bind();
    updateClock();
    setInterval(updateClock, 1000);
    loadState();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
