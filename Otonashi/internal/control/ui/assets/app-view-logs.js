import { ROOT, state, ICONS, esc, num, api, showToast } from './app-core.js';

  const LOGS_PATH = '/api/logs';
  // 3 秒增量轮询：只在页面可见且停留在日志页签时运行，切走或隐藏立即停止。
  const LOG_POLL_INTERVAL = 3000;
  // 客户端最多保留的条目数，避免长时间盯屏把 DOM 撑大。
  const LOG_CLIENT_LIMIT = 500;
  const LOG_LEVELS = Object.freeze([
    Object.freeze({ key: 'all', label: '全部' }),
    Object.freeze({ key: 'warn', label: '仅告警+错误 (WARN+)' }),
    Object.freeze({ key: 'error', label: '仅错误 (ERROR)' }),
  ]);

  const logsState = {
    entries: [],
    latestSeq: 0,
    totalCaptured: 0,
    capacity: 0,
    dropped: 0,
    effectiveLevel: '',
    level: 'all',
    query: '',
    follow: true,
    paused: false,
    clearSeq: 0,
    timer: null,
    busy: false,
    loaded: false,
  };

  function logsQueryString(since) {
    const params = new URLSearchParams();
    params.set('level', logsState.level);
    if (logsState.query) params.set('q', logsState.query);
    params.set('since', String(since));
    params.set('limit', '200');
    return params.toString();
  }

  function mergeLogEntries(incoming, replace) {
    const merged = replace ? incoming.slice() : logsState.entries.concat(incoming);
    merged.sort((left, right) => num(left.seq) - num(right.seq));
    const seen = new Set();
    const unique = [];
    for (const entry of merged) {
      const seq = num(entry.seq);
      if (seen.has(seq)) continue;
      seen.add(seq);
      unique.push(entry);
    }
    return unique.length > LOG_CLIENT_LIMIT ? unique.slice(unique.length - LOG_CLIENT_LIMIT) : unique;
  }

  async function loadLogs(options = {}) {
    const replace = options.incremental !== true || !logsState.loaded;
    const since = replace ? 0 : logsState.latestSeq;
    const data = await api(`${LOGS_PATH}?${logsQueryString(since)}`);
    const incoming = Array.isArray(data.entries) ? data.entries : [];
    logsState.entries = mergeLogEntries(incoming, replace);
    logsState.latestSeq = num(data.latest_seq);
    logsState.totalCaptured = num(data.total_captured);
    logsState.capacity = num(data.capacity);
    logsState.dropped = num(data.dropped_total);
    logsState.effectiveLevel = data.effective_level || '';
    logsState.loaded = true;
    if (options.render !== false && state.view === 'logs' && !state.config) {
      if (replace) renderLogsView();
      else updateLogsStream();
    }
  }

  function visibleLogEntries() {
    return logsState.entries.filter((entry) => num(entry.seq) > logsState.clearSeq);
  }

  function logTime(value) {
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return '—';
    const pad = (input, length = 2) => String(input).padStart(length, '0');
    return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}.${pad(date.getMilliseconds(), 3)}`;
  }

  function logLevelKey(level) {
    const text = String(level || '').toUpperCase();
    if (text === 'WARN') return 'warn';
    if (text === 'ERROR') return 'error';
    return 'info';
  }

  function logAttrHTML(attr) {
    return `<span class="log-attr"><b>${esc(attr.key)}</b>=${esc(attr.value)}</span>`;
  }

  function logRowHTML(entry) {
    const key = logLevelKey(entry.level);
    const attrs = Array.isArray(entry.attrs) ? entry.attrs : [];
    const attrHTML = attrs.length ? `<span class="log-row__attrs">${attrs.map(logAttrHTML).join('')}</span>` : '';
    return `<li class="log-row log-row--${key}">
      <time class="log-row__time">${esc(logTime(entry.time))}</time>
      <span class="log-badge log-badge--${key}">${esc(String(entry.level || 'INFO').toUpperCase())}</span>
      <span class="log-row__body"><span class="log-row__msg">${esc(entry.msg)}</span>${attrHTML}</span>
    </li>`;
  }

  function logsStreamHTML() {
    // 默认最新在顶部：打开即看到最新一条，与 since 增量追加天然一致。
    const visible = visibleLogEntries();
    if (!visible.length) {
      const hint = logsState.loaded
        ? '当前过滤条件下没有日志。可点「恢复全部」或调整级别与关键词。'
        : '正在读取进程内存日志…';
      return `<p class="logs__empty">${esc(hint)}</p>`;
    }
    return `<ol class="log-list" id="log-list">${visible.slice().reverse().map(logRowHTML).join('')}</ol>`;
  }

  function logsSummaryHTML() {
    const dropped = logsState.dropped > 0
      ? `<span>历史覆盖丢弃 <strong>${esc(String(logsState.dropped))}</strong> 条</span>`
      : '';
    const level = logsState.effectiveLevel ? `<span>log.level: <strong>${esc(logsState.effectiveLevel)}</strong></span>` : '';
    const hidden = logsState.clearSeq > 0 ? '<span>已清空屏幕（服务端缓存未删）</span>' : '';
    return `<span>已捕获 <strong>${esc(String(logsState.totalCaptured))}</strong> / <strong>${esc(String(logsState.capacity))}</strong> 条</span>
      ${dropped}${level}${hidden}
      <span class="logs__summary-note">进程内存环形缓冲 · 已脱敏 · 只读</span>`;
  }

  function logsToolbarHTML() {
    const buttons = LOG_LEVELS.map((item) => `<button class="segmented__btn ${logsState.level === item.key ? 'is-active' : ''}" type="button" data-action="log-level" data-level="${item.key}" aria-pressed="${logsState.level === item.key}">${esc(item.label)}</button>`).join('');
    const paused = logsState.paused;
    return `<div class="panel logs__toolbar" data-audit-card>
      <div class="segmented" role="group" aria-label="日志级别">${buttons}</div>
      <div class="search-box">${ICONS.search}<input class="input" id="log-search" type="search" autocomplete="off" spellcheck="false" placeholder="搜索消息、字段或级别…" aria-label="搜索运行日志" value="${esc(logsState.query)}"></div>
      <label class="logs__follow"><input type="checkbox" id="log-follow" ${logsState.follow ? 'checked' : ''}>自动跟踪</label>
      <div class="logs__actions">
        <button class="btn btn--small" type="button" data-action="log-pause" aria-pressed="${paused}">${paused ? '继续' : '暂停'}</button>
        <button class="btn btn--small" type="button" data-action="log-refresh">刷新</button>
        <button class="btn btn--small" type="button" data-action="log-clear">清空屏幕</button>
        <button class="btn btn--small" type="button" data-action="log-restore">恢复全部</button>
        <button class="btn btn--small" type="button" data-action="log-copy">复制日志</button>
      </div>
    </div>`;
  }

  function renderLogsView() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    root.dataset.renderedView = 'logs';
    root.innerHTML = `<div class="logs">
      ${logsToolbarHTML()}
      <div class="panel logs__summary" id="log-summary" data-audit-card>${logsSummaryHTML()}</div>
      <div class="panel logs__stream" id="log-stream" data-audit-card>${logsStreamHTML()}</div>
    </div>`;
  }

  // 局部刷新：搜索框与开关保持焦点与勾选状态，只重绘摘要与日志流。
  function updateLogsStream() {
    const root = ROOT.querySelector('#view-root');
    if (!root || root.dataset.renderedView !== 'logs') {
      renderLogsView();
      return;
    }
    const summary = root.querySelector('#log-summary');
    const stream = root.querySelector('#log-stream');
    if (summary) summary.innerHTML = logsSummaryHTML();
    if (stream) stream.innerHTML = logsStreamHTML();
    const levelButtons = root.querySelectorAll('[data-action="log-level"]');
    levelButtons.forEach((button) => {
      const active = button.dataset.level === logsState.level;
      button.classList.toggle('is-active', active);
      button.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
    const pauseButton = root.querySelector('[data-action="log-pause"]');
    if (pauseButton) {
      pauseButton.textContent = logsState.paused ? '继续' : '暂停';
      pauseButton.setAttribute('aria-pressed', logsState.paused ? 'true' : 'false');
    }
  }

  function logsPollingAllowed() {
    return state.authenticated
      && state.view === 'logs'
      && !state.config
      && document.visibilityState === 'visible'
      && logsState.follow
      && !logsState.paused;
  }

  async function logsTick() {
    if (!logsPollingAllowed() || logsState.busy) return;
    logsState.busy = true;
    try {
      await loadLogs({ incremental: true });
    } catch (error) {
      if (error.status !== 401) showToast(error.message || '运行日志刷新失败。', 'warn', 2600);
    } finally {
      logsState.busy = false;
    }
  }

  function startLogsPolling() {
    stopLogsPolling();
    logsState.timer = window.setInterval(logsTick, LOG_POLL_INTERVAL);
  }

  function stopLogsPolling() {
    if (logsState.timer) {
      window.clearInterval(logsState.timer);
      logsState.timer = null;
    }
  }

  function resetLogsState() {
    stopLogsPolling();
    logsState.entries = [];
    logsState.latestSeq = 0;
    logsState.loaded = false;
    logsState.clearSeq = 0;
    logsState.paused = false;
    logsState.busy = false;
  }

  async function setLogLevel(level) {
    const next = LOG_LEVELS.some((item) => item.key === level) ? level : 'all';
    if (logsState.level === next) return;
    logsState.level = next;
    await reloadLogs();
  }

  function setLogQuery(query) {
    const next = String(query || '');
    if (logsState.query === next) return;
    logsState.query = next;
    reloadLogs();
  }

  async function reloadLogs() {
    try {
      await loadLogs({ incremental: false });
    } catch (error) {
      if (error.status !== 401) showToast(error.message || '运行日志读取失败。', 'bad');
    }
  }

  function setLogFollow(enabled) {
    logsState.follow = Boolean(enabled);
    if (!logsState.follow) stopLogsPolling();
    else if (state.view === 'logs') startLogsPolling();
  }

  function toggleLogPause() {
    logsState.paused = !logsState.paused;
    if (logsState.paused) stopLogsPolling();
    else if (state.view === 'logs') startLogsPolling();
    updateLogsStream();
  }

  function clearLogsView() {
    logsState.clearSeq = logsState.latestSeq;
    updateLogsStream();
  }

  function restoreLogsView() {
    logsState.clearSeq = 0;
    reloadLogs();
  }

  function logsClipboardText() {
    const lines = visibleLogEntries().map((entry) => {
      const attrs = Array.isArray(entry.attrs) ? entry.attrs : [];
      const attrText = attrs.length ? ' ' + attrs.map((attr) => `${attr.key}=${attr.value}`).join(' ') : '';
      return `${logTime(entry.time)} ${String(entry.level || 'INFO').toUpperCase()} ${entry.msg}${attrText}`;
    });
    return lines.join('\n');
  }

  async function copyLogs() {
    const text = logsClipboardText();
    if (!text) {
      showToast('当前没有可复制的日志。', 'warn', 2400);
      return;
    }
    try {
      await navigator.clipboard.writeText(text);
      showToast(`已复制 ${visibleLogEntries().length} 条脱敏日志。`, 'good', 2400);
    } catch {
      showToast('浏览器拒绝了剪贴板写入，请手动选择复制。', 'warn', 3200);
    }
  }

export {
  LOG_LEVELS,
  logsState,
  loadLogs,
  renderLogsView,
  updateLogsStream,
  startLogsPolling,
  stopLogsPolling,
  resetLogsState,
  setLogLevel,
  setLogQuery,
  setLogFollow,
  toggleLogPause,
  reloadLogs,
  clearLogsView,
  restoreLogsView,
  copyLogs,
  visibleLogEntries,
  logTime,
};
