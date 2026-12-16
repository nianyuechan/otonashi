import { ROOT, state, ICONS, api, esc, num, fmtInt, fmtDuration, greeting, THEME_META, showToast } from './app-core.js';
import { errorPanel } from './app.js';
import { PLUGIN_SHARED_IDS, PLUGIN_TITLES, PLUGIN_SUITES, PLUGIN_GROUP_ORDER, suiteForPluginId } from './app-view-plugins.js';
import { formatSystemValue } from './app-view-system.js';

  // ---------------------------------------------------------------------
  // 总览看板模型：10 张固定卡片 + localStorage 持久化
  // ---------------------------------------------------------------------

  const BOARD_KEY = 'otonashi.control.overview_board';
  const BOARD_VERSION = 1;
  const BOARD_TITLE_MAX = 24;

  const PULSE_IDS = Object.freeze(['onebot', 'traffic', 'render', 'triggers']);
  const PANEL_IDS = Object.freeze(['stats', 'plugins', 'accounts', 'system', 'summary']);
  // 主机资源是第 10 张卡：它不挤进左右两栏，而是整块放在 .split-grid 的上方或下方。
  const HOST_CARD_ID = 'host';
  const HOST_POSITIONS = Object.freeze(['top', 'bottom']);
  const HOST_DEFAULT_POSITION = 'bottom';

  const PULSE_DEFAULTS = Object.freeze({
    onebot: Object.freeze({ title: 'OneBot 连接' }),
    traffic: Object.freeze({ title: '事件总数', altTitle: '消息总数' }),
    render: Object.freeze({ title: '渲染延迟' }),
    triggers: Object.freeze({ title: '触发总量' }),
  });

  const PANEL_DEFAULTS = Object.freeze({
    stats: Object.freeze({ title: '指令统计', sub: '全局指令计数与插件分布' }),
    plugins: Object.freeze({ title: '插件工作台', sub: '' }),
    accounts: Object.freeze({ title: '账号路由', sub: 'account_id 已在服务端脱敏' }),
    system: Object.freeze({ title: '系统视图', sub: '只读白名单 · 修改需重启' }),
    summary: Object.freeze({ title: '运行概览', sub: '无外网托管 · 静态资源内嵌 · 连接/端口/存储需重启。' }),
  });

  const HOST_DEFAULTS = Object.freeze({
    host: Object.freeze({ title: '主机资源' }),
  });

  const METRIC_OPTIONS = Object.freeze({
    traffic: Object.freeze([
      Object.freeze({ key: 'events', label: '事件总数' }),
      Object.freeze({ key: 'messages', label: '消息总数' }),
    ]),
    render: Object.freeze([
      Object.freeze({ key: 'latency', label: '延迟(ms)' }),
      Object.freeze({ key: 'total', label: '累计渲染次数' }),
    ]),
    triggers: Object.freeze([
      Object.freeze({ key: 'total', label: '触发总量' }),
      Object.freeze({ key: 'failed', label: '失败数' }),
    ]),
  });

  const boardState = { editing: false, dragId: '', dragGroup: '', justEntered: false };

  function defaultBoard() {
    return {
      v: BOARD_VERSION,
      pulse: PULSE_IDS.slice(),
      left: ['stats', 'plugins'],
      right: ['accounts', 'system', 'summary'],
      hidden: [],
      titles: {},
      metrics: { traffic: 'events', render: 'latency', triggers: 'total' },
      hostPosition: HOST_DEFAULT_POSITION,
    };
  }

  function isKnownCard(id) {
    return PULSE_IDS.includes(id) || PANEL_IDS.includes(id) || id === HOST_CARD_ID;
  }

  // 白名单清洗：未知 id 丢弃、缺省卡片补齐、标题裁剪、口径枚举校验。
  function sanitizeBoard(raw) {
    const base = defaultBoard();
    if (!raw || typeof raw !== 'object') return base;
    if (raw.v !== undefined && raw.v !== BOARD_VERSION) return base;

    const cleanOrder = (value, ids) => {
      const list = Array.isArray(value) ? value.filter((id) => typeof id === 'string' && ids.includes(id)) : [];
      const seen = new Set();
      const out = [];
      list.forEach((id) => {
        if (!seen.has(id)) {
          seen.add(id);
          out.push(id);
        }
      });
      return { out, seen };
    };

    const pulse = cleanOrder(raw.pulse, PULSE_IDS);
    const pulseOut = pulse.out.slice();
    PULSE_IDS.forEach((id) => {
      if (!pulse.seen.has(id)) pulseOut.push(id);
    });

    const left = cleanOrder(raw.left, PANEL_IDS);
    const right = cleanOrder(raw.right, PANEL_IDS);
    const leftOut = left.out.slice();
    const used = new Set(leftOut);
    const rightOut = [];
    right.out.forEach((id) => {
      if (!used.has(id)) {
        used.add(id);
        rightOut.push(id);
      }
    });
    PANEL_IDS.forEach((id) => {
      if (!used.has(id)) {
        used.add(id);
        rightOut.push(id);
      }
    });

    const hidden = Array.isArray(raw.hidden)
      ? raw.hidden.filter((id) => typeof id === 'string' && isKnownCard(id))
      : [];

    const titles = {};
    if (raw.titles && typeof raw.titles === 'object') {
      Object.keys(raw.titles).forEach((id) => {
        if (!isKnownCard(id)) return;
        const value = raw.titles[id];
        if (typeof value !== 'string') return;
        const text = value.trim().slice(0, BOARD_TITLE_MAX);
        if (text) titles[id] = text;
      });
    }

    const metrics = { ...base.metrics };
    if (raw.metrics && typeof raw.metrics === 'object') {
      Object.keys(METRIC_OPTIONS).forEach((id) => {
        const value = raw.metrics[id];
        if (METRIC_OPTIONS[id].some((option) => option.key === value)) metrics[id] = value;
      });
    }

    // 阶段 O 的旧缓存没有 hostPosition：平滑补齐到默认位置，已有设定一律保留。
    const hostPosition = HOST_POSITIONS.includes(raw.hostPosition) ? raw.hostPosition : HOST_DEFAULT_POSITION;

    return {
      v: BOARD_VERSION,
      pulse: pulseOut,
      left: leftOut,
      right: rightOut,
      hidden,
      titles,
      metrics,
      hostPosition,
    };
  }

  function loadBoard() {
    try {
      const raw = window.localStorage.getItem(BOARD_KEY);
      if (!raw) return defaultBoard();
      return sanitizeBoard(JSON.parse(raw));
    } catch {
      // 损坏 JSON 或 localStorage 不可用：平滑回退默认看板，绝不抛异常。
      return defaultBoard();
    }
  }

  function saveBoard() {
    try {
      window.localStorage.setItem(BOARD_KEY, JSON.stringify(board));
    } catch {
      // 隐私模式等场景下只保留内存态。
    }
  }

  let board = loadBoard();

  function boardMetric(id) {
    return board.metrics[id] || 'events';
  }

  function defaultTitle(id) {
    if (id === 'traffic' && boardMetric('traffic') === 'messages') return PULSE_DEFAULTS.traffic.altTitle;
    const def = PULSE_DEFAULTS[id] || PANEL_DEFAULTS[id] || HOST_DEFAULTS[id];
    return def ? def.title : id;
  }

  function boardTitle(id) {
    const custom = board.titles[id];
    if (typeof custom === 'string' && custom.trim()) return custom.trim();
    return defaultTitle(id);
  }

  function setBoardTitle(id, value) {
    if (!isKnownCard(id)) return;
    const text = String(value === undefined || value === null ? '' : value).slice(0, BOARD_TITLE_MAX);
    if (text.trim()) board.titles[id] = text;
    else delete board.titles[id];
    saveBoard();
  }

  // 失焦收尾：空串回退默认标题，并把输入框同步为最终标题。
  function commitBoardTitle(id, value) {
    if (!isKnownCard(id)) return;
    const text = String(value === undefined || value === null ? '' : value).trim().slice(0, BOARD_TITLE_MAX);
    if (text) board.titles[id] = text;
    else delete board.titles[id];
    saveBoard();
    const input = ROOT.querySelector(`[data-board-title="${id}"]`);
    if (input) input.value = boardTitle(id);
  }

  function setBoardMetric(id, metric) {
    const options = METRIC_OPTIONS[id];
    if (!options || !options.some((option) => option.key === metric)) return;
    board.metrics[id] = metric;
    saveBoard();
  }

  function isHidden(id) {
    return board.hidden.includes(id);
  }

  function hideCard(id) {
    if (!isKnownCard(id) || isHidden(id)) return;
    board.hidden.push(id);
    saveBoard();
  }

  function showCard(id) {
    if (!isKnownCard(id)) return;
    board.hidden = board.hidden.filter((item) => item !== id);
    saveBoard();
  }

  function showAllCards() {
    board.hidden = [];
    saveBoard();
  }

  function visiblePulse() {
    return board.pulse.filter((id) => !isHidden(id));
  }

  function visibleLeft() {
    return board.left.filter((id) => !isHidden(id));
  }

  function visibleRight() {
    return board.right.filter((id) => !isHidden(id));
  }

  // 主机资源卡只有一张，隐藏时整块消失。
  function visibleHost() {
    return isHidden(HOST_CARD_ID) ? null : HOST_CARD_ID;
  }

  function moveInList(list, id, delta) {
    const index = list.indexOf(id);
    if (index < 0) return false;
    const target = index + delta;
    if (delta === 0 || target < 0 || target >= list.length) return false;
    list.splice(index, 1);
    list.splice(target, 0, id);
    return true;
  }

  function moveCard(id, dir) {
    if (!isKnownCard(id) || isHidden(id)) return false;
    if (id === HOST_CARD_ID) {
      // 主机资源卡只有「整块在主体区上方 / 下方」两种位置，不参与左右分栏。
      const next = dir === 'up' ? 'top' : (dir === 'down' ? 'bottom' : '');
      if (!next || next === board.hostPosition) return false;
      board.hostPosition = next;
      saveBoard();
      return true;
    }
    let changed = false;
    if (PULSE_IDS.includes(id)) {
      changed = moveInList(board.pulse, id, dir === 'up' ? -1 : (dir === 'down' ? 1 : 0));
    } else if (dir === 'left' || dir === 'right') {
      const from = board.left.includes(id) ? board.left : board.right;
      const to = dir === 'left' ? board.left : board.right;
      if (from !== to) {
        const index = from.indexOf(id);
        if (index >= 0) {
          from.splice(index, 1);
          to.push(id);
          changed = true;
        }
      }
    } else {
      const list = board.left.includes(id) ? board.left : board.right;
      changed = moveInList(list, id, dir === 'up' ? -1 : (dir === 'down' ? 1 : 0));
    }
    if (changed) saveBoard();
    return changed;
  }

  function reorderTo(group, id, targetId) {
    if (group === 'pulse') {
      const list = board.pulse;
      const from = list.indexOf(id);
      if (from < 0) return;
      list.splice(from, 1);
      const insertAt = list.indexOf(targetId);
      list.splice(insertAt < 0 ? list.length : insertAt, 0, id);
      return;
    }
    const fromList = board.left.includes(id) ? board.left : board.right;
    const toList = board.left.includes(targetId) ? board.left : board.right;
    const from = fromList.indexOf(id);
    if (from < 0) return;
    fromList.splice(from, 1);
    const insertAt = toList.indexOf(targetId);
    if (insertAt < 0) toList.push(id);
    else toList.splice(insertAt, 0, id);
  }

  function resetBoard() {
    board = defaultBoard();
    saveBoard();
    boardState.dragId = '';
    boardState.dragGroup = '';
  }

  function setBoardEditing(editing) {
    boardState.editing = Boolean(editing);
    boardState.dragId = '';
    boardState.dragGroup = '';
    // 只有进入编辑态的那一轮渲染播放控件入场动画。
    boardState.justEntered = Boolean(editing);
  }

  // 切走视图时只清编辑态，不重绘（视图本身正在切换）。
  function exitBoardEdit() {
    setBoardEditing(false);
  }

  function boardEditing() {
    return boardState.editing;
  }

  function boardHasFocus() {
    const active = document.activeElement;
    return Boolean(active && active.dataset && active.dataset.boardTitle);
  }

  // ---------------------------------------------------------------------
  // 卡片渲染
  // ---------------------------------------------------------------------

  function boardToolsHTML(id) {
    if (id === HOST_CARD_ID) {
      // 主机资源卡是整块卡片：↑ / ↓ 表示移到主体区上方 / 下方，没有左右分栏。
      return `<span class="board-tools">
        <button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="up" title="移到主体区上方" aria-label="移到主体区上方">↑</button>
        <button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="down" title="移到主体区下方" aria-label="移到主体区下方">↓</button>
        <button class="board-tool board-tool--hide" type="button" data-action="board-hide" data-board-id="${id}" title="隐藏这张卡片" aria-label="隐藏这张卡片">×</button>
      </span>`;
    }
    const isPulse = PULSE_IDS.includes(id);
    const arrows = isPulse
      ? `<button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="up" title="上移" aria-label="上移">↑</button>
        <button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="down" title="下移" aria-label="下移">↓</button>`
      : `<button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="up" title="上移" aria-label="上移">↑</button>
        <button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="down" title="下移" aria-label="下移">↓</button>
        <button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="left" title="移到左栏" aria-label="移到左栏">←</button>
        <button class="board-tool" type="button" data-action="board-move" data-board-id="${id}" data-board-dir="right" title="移到右栏" aria-label="移到右栏">→</button>`;
    return `<span class="board-tools">${arrows}
      <button class="board-tool board-tool--hide" type="button" data-action="board-hide" data-board-id="${id}" title="隐藏这张卡片" aria-label="隐藏这张卡片">×</button>
    </span>`;
  }

  function boardMetricHTML(id) {
    const options = METRIC_OPTIONS[id];
    if (!options) return '';
    const current = boardMetric(id);
    const buttons = options.map((option) => `<button class="board-metric__btn ${current === option.key ? 'is-active' : ''}" type="button" data-action="board-metric" data-board-id="${id}" data-metric="${option.key}" aria-pressed="${current === option.key}">${esc(option.label)}</button>`).join('');
    return `<span class="board-metric" role="group" aria-label="统计口径">${buttons}</span>`;
  }

  function boardTitleInputHTML(id, extraClass = '') {
    return `<input class="board-title-input ${extraClass}" type="text" maxlength="${BOARD_TITLE_MAX}" data-board-title="${id}" value="${esc(boardTitle(id))}" aria-label="卡片标题" autocomplete="off" spellcheck="false">`;
  }

  function pulseCardData(id, model) {
    const dispatcher = model.dispatcher || {};
    if (id === 'onebot') {
      return {
        value: model.online ? '在线' : '离线',
        meta: `连接 ${fmtInt(model.onebot.connect_total)} · 断开 ${fmtInt(model.onebot.disconnect_total)} · 异常 ${fmtInt(model.onebot.malformed_events_total)}`,
        icon: ICONS.overview,
        tone: model.online ? 'pulse-card--good' : 'pulse-card--alert',
      };
    }
    if (id === 'traffic') {
      if (boardMetric('traffic') === 'messages') {
        return {
          value: fmtInt(dispatcher.messages_total),
          meta: `全部事件 ${fmtInt(dispatcher.delivered_total)} · 队列 ${fmtInt(dispatcher.queue_depth)} · 丢弃 ${fmtInt(model.dropped)}`,
          icon: ICONS.plugins,
          tone: model.dropped > 0 ? 'pulse-card--alert' : '',
        };
      }
      return {
        value: fmtInt(dispatcher.delivered_total),
        meta: `队列 ${fmtInt(dispatcher.queue_depth)} · 已丢弃 ${fmtInt(model.dropped)}`,
        icon: ICONS.plugins,
        tone: model.dropped > 0 ? 'pulse-card--alert' : '',
      };
    }
    if (id === 'render') {
      if (boardMetric('render') === 'total') {
        return {
          value: fmtInt(model.render.requests_total),
          meta: `失败 ${fmtInt(model.render.failures_total)} · 兜底 ${fmtInt(model.render.fallbacks_total)}${model.probe ? ` · 延迟 ${fmtInt(model.probe.latency_ms)}ms` : ''}`,
          icon: ICONS.shield,
          tone: model.renderOK ? 'pulse-card--good' : (model.probe ? 'pulse-card--alert' : ''),
        };
      }
      return {
        value: model.probe ? `${fmtInt(model.probe.latency_ms)}<small>ms</small>` : '未探活',
        meta: `请求 ${fmtInt(model.render.requests_total)} · 失败 ${fmtInt(model.render.failures_total)} · 兜底 ${fmtInt(model.render.fallbacks_total)}`,
        icon: ICONS.shield,
        tone: model.renderOK ? 'pulse-card--good' : (model.probe ? 'pulse-card--alert' : ''),
      };
    }
    if (boardMetric('triggers') === 'failed') {
      return {
        value: fmtInt(model.stats.failed_total),
        meta: `触发 ${fmtInt(model.stats.triggered_total)} · 拒绝 ${fmtInt(model.stats.denied_total)} · 冷却 ${fmtInt(model.stats.cooldown_total)}`,
        icon: ICONS.overview,
        tone: num(model.stats.failed_total) > 0 ? 'pulse-card--alert' : '',
      };
    }
    return {
      value: fmtInt(model.stats.triggered_total),
      meta: `失败 ${fmtInt(model.stats.failed_total)} · 拒绝 ${fmtInt(model.stats.denied_total)} · 冷却 ${fmtInt(model.stats.cooldown_total)}`,
      icon: ICONS.overview,
      tone: num(model.stats.failed_total) > 0 ? 'pulse-card--alert' : '',
    };
  }

  function pulseCardHTML(id, model) {
    const data = pulseCardData(id, model);
    const editing = boardState.editing;
    const titleHTML = editing
      ? boardTitleInputHTML(id, 'board-title-input--pulse')
      : `<p class="pulse-card__label">${esc(boardTitle(id))}</p>`;
    const tools = editing ? boardToolsHTML(id) : '';
    const metric = editing ? boardMetricHTML(id) : '';
    const drag = editing ? ' draggable="true"' : '';
    return `<article class="pulse-card ${data.tone} ${editing ? 'board-card' : ''}" data-board-card="${id}" data-board-group="pulse"${drag} data-audit-card>
      <div class="pulse-card__top"><span class="pulse-card__icon">${data.icon}</span>${tools}</div>
      ${titleHTML}
      <p class="pulse-card__value">${data.value}</p>
      <p class="pulse-card__meta">${data.meta}</p>
      ${metric}
    </article>`;
  }

  function panelHeadHTML(id, model, sideHTML) {
    const editing = boardState.editing;
    const titleHTML = editing ? boardTitleInputHTML(id) : `<h2>${esc(boardTitle(id))}</h2>`;
    const tools = editing ? boardToolsHTML(id) : '';
    const def = PANEL_DEFAULTS[id];
    let sub = def.sub;
    if (id === 'plugins') sub = `<p id="ov-plugin-summary">${pluginOverviewSummary(model.statModules)}</p>`;
    else sub = `<p>${esc(sub)}</p>`;
    return `<div class="panel__head">
      <div class="board-head">${titleHTML}${sub}</div>
      <div class="panel__head-side">${sideHTML}${tools}</div>
    </div>`;
  }

  function panelCardHTML(id, model) {
    const editing = boardState.editing;
    const drag = editing ? ' draggable="true"' : '';
    const cls = `panel ${editing ? 'board-card' : ''}${id === 'summary' ? ' boundary-panel' : ''}`;
    if (id === 'stats') {
      return `<section class="${cls}" data-board-card="stats" data-board-group="panel"${drag} data-audit-card>
        ${panelHeadHTML(id, model, '<span class="pill"><span class="pill__dot"></span>MEMORY SNAPSHOT</span>')}
        <div id="ov-trigger-body">${triggerBodyHTML(model)}</div>
      </section>`;
    }
    if (id === 'plugins') {
      return `<section class="${cls}" data-board-card="plugins" data-board-group="panel"${drag} data-audit-card>
        ${panelHeadHTML(id, model, '<button class="btn btn--small" type="button" data-action="view" data-view="plugins">打开</button>')}
        <div class="chips" id="ov-plugin-chips">${pluginChipsHTML(model.statModules)}</div>
      </section>`;
    }
    if (id === 'accounts') {
      return `<section class="${cls}" data-board-card="accounts" data-board-group="panel"${drag} data-audit-card>
        ${panelHeadHTML(id, model, `<span class="badge">${model.accounts.length} ROUTES</span>`)}
        <div class="account-list" id="ov-account-list">${accountListHTML(model)}</div>
      </section>`;
    }
    if (id === 'system') {
      return `<section class="${cls}" data-board-card="system" data-board-group="panel"${drag} data-audit-card>
        ${panelHeadHTML(id, model, '<button class="btn btn--small" type="button" data-action="view" data-view="system">查看全部</button>')}
        <div id="ov-system-rows">${systemRowsHTML(model.systemPreview)}</div>
      </section>`;
    }
    return `<section class="${cls}" data-board-card="summary" data-board-group="panel"${drag} data-audit-card>
      <div class="boundary-panel__head">
        <div class="boundary-panel__title">
          ${editing ? boardTitleInputHTML('summary') : `<h2>${esc(boardTitle('summary'))}</h2>`}
          <span class="badge badge--hot">STRICT CSP</span>
        </div>
        <p>无外网托管 · 静态资源内嵌 · 连接/端口/存储需重启。</p>
      </div>
      ${editing ? `<div class="board-panel-tools">${boardToolsHTML('summary')}</div>` : ''}
      <div class="boundary-facts" id="ov-boundary-stats">${boundaryStatsHTML(model)}</div>
    </section>`;
  }

  // ---------------------------------------------------------------------
  // 主机资源卡（第 10 张）：CPU 使用率 + 每核热力格、内存双色叠层、运行进程
  // 所有着色都走 CSS 类与 data-heat，进度条宽度只写 SVG 属性，零内联样式。
  // ---------------------------------------------------------------------

  function hostHeatLevel(percent) {
    if (percent >= 88) return 5;
    if (percent >= 70) return 4;
    if (percent >= 50) return 3;
    if (percent >= 30) return 2;
    if (percent >= 10) return 1;
    return 0;
  }

  function hostPercentText(percent) {
    const value = Number(percent);
    if (!Number.isFinite(value)) return '—';
    return `${value.toFixed(1)}%`;
  }

  function fmtHostBytes(value) {
    const bytes = Number(value) || 0;
    if (bytes >= 1073741824) return `${(bytes / 1073741824).toFixed(2)} GB`;
    if (bytes >= 1048576) return `${(bytes / 1048576).toFixed(1)} MB`;
    if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${Math.round(bytes)} B`;
  }

  function hostBarHTML(percent, label) {
    const width = Math.max(0, Math.min(100, Number(percent) || 0));
    return `<svg class="host-bar" viewBox="0 0 100 6" preserveAspectRatio="none" role="img" aria-label="${esc(label)}">
      <defs><clipPath id="host-bar-cpu"><rect x="0" y="0" width="100" height="6" rx="3"></rect></clipPath></defs>
      <g clip-path="url(#host-bar-cpu)">
        <rect class="host-bar__track" x="0" y="0" width="100" height="6"></rect>
        <rect class="host-bar__fill" x="0" y="0" width="${width.toFixed(2)}" height="6"></rect>
      </g>
    </svg>`;
  }

  function hostMemoryBarHTML(procPercent, otherPercent, label) {
    const proc = Math.max(0, Math.min(100, Number(procPercent) || 0));
    const other = Math.max(0, Math.min(100 - proc, Number(otherPercent) || 0));
    return `<svg class="host-bar" viewBox="0 0 100 6" preserveAspectRatio="none" role="img" aria-label="${esc(label)}">
      <defs><clipPath id="host-bar-mem"><rect x="0" y="0" width="100" height="6" rx="3"></rect></clipPath></defs>
      <g clip-path="url(#host-bar-mem)">
        <rect class="host-bar__track" x="0" y="0" width="100" height="6"></rect>
        <rect class="host-bar__proc" x="0" y="0" width="${proc.toFixed(2)}" height="6"></rect>
        <rect class="host-bar__other" x="${proc.toFixed(2)}" y="0" width="${other.toFixed(2)}" height="6"></rect>
      </g>
    </svg>`;
  }

  function hostCoreGridHTML(perCore) {
    if (!Array.isArray(perCore) || !perCore.length) {
      return '<p class="host-card__empty">核心占用数据暂不可用。</p>';
    }
    const cells = perCore.map((value, index) => {
      const percent = Number(value) || 0;
      return `<span class="host-core" data-heat="${hostHeatLevel(percent)}" title="核心 ${index} · ${percent.toFixed(1)}%" role="listitem">${index}</span>`;
    }).join('');
    return `<div class="host-cores" role="list" aria-label="各核心占用率">${cells}</div>`;
  }

  function hostCardHTML(model) {
    const snapshot = model.host || {};
    const cpu = snapshot.cpu || {};
    const memory = snapshot.memory || {};
    const process = snapshot.process || {};
    const cores = Number(cpu.logical_cores) || 0;
    const usage = Number(cpu.usage_percent) || 0;
    const cpuModel = cpu.model ? String(cpu.model) : `${cores} 核处理器`;
    const goVersion = process.go_version ? String(process.go_version) : 'Go';
    const memTotal = Number(memory.total_bytes) || 0;
    const memOther = Number(memory.other_used_bytes) || 0;
    const procRSS = Number(memory.process_rss_bytes) || 0;
    const memPercent = Number(memory.usage_percent) || 0;
    const procPercent = memTotal > 0 ? (procRSS / memTotal) * 100 : 0;
    const otherPercent = memTotal > 0 ? (memOther / memTotal) * 100 : 0;
    const loadAvg = Array.isArray(cpu.load_avg) ? cpu.load_avg : [];
    // Windows 没有真实 load average：显示活跃核心与平台，绝不伪造 0.00。
    const cpuDetail = loadAvg.length >= 3
      ? `负载：${loadAvg.map((value) => (Number(value) || 0).toFixed(2)).join(' / ')}`
      : `活跃核心 ${Number(cpu.active_cores) || 0} / ${cores} · ${process.os || ''}/${process.arch || ''}`;
    const editing = boardState.editing;
    const titleHTML = editing ? boardTitleInputHTML(HOST_CARD_ID) : `<h2>${esc(boardTitle(HOST_CARD_ID))}</h2>`;
    const tools = editing ? boardToolsHTML(HOST_CARD_ID) : '';
    const drag = editing ? ' draggable="true"' : '';
    const tone = usage >= 80 ? ' host-card--hot' : '';
    return `<section class="panel host-card${tone} ${editing ? 'board-card' : ''}" data-board-card="host" data-board-group="host"${drag} data-audit-card>
      <div class="panel__head">
        <div class="board-head">${titleHTML}<p>${esc(cpuModel)} · ${cores} 核 · Go ${esc(goVersion)}</p></div>
        <div class="panel__head-side">
          <button class="btn btn--small" type="button" data-action="host-refresh">刷新</button>${tools}
        </div>
      </div>
      <div class="host-card__grid">
        <section class="host-cell">
          <header class="host-cell__head"><h3>CPU 使用率</h3><span class="host-cell__value" data-host="cpu-percent">${esc(hostPercentText(usage))}</span></header>
          <p class="host-cell__meta">${cores} 核</p>
          ${hostBarHTML(usage, `CPU 使用率 ${hostPercentText(usage)}`)}
          <p class="host-cell__meta" data-host="cpu-detail">${esc(cpuDetail)}</p>
          ${hostCoreGridHTML(cpu.per_core_percent)}
        </section>
        <section class="host-cell">
          <header class="host-cell__head"><h3>内存使用</h3><span class="host-cell__value" data-host="mem-percent">${esc(hostPercentText(memPercent))}</span></header>
          <p class="host-cell__meta">总内存 ${esc(fmtHostBytes(memTotal))}</p>
          ${hostMemoryBarHTML(procPercent, otherPercent, `内存使用 ${hostPercentText(memPercent)}`)}
          <ul class="host-legend">
            <li><span class="host-legend__dot host-legend__dot--proc"></span>音无进程 ${esc(fmtHostBytes(procRSS))}</li>
            <li><span class="host-legend__dot host-legend__dot--other"></span>其他已用 ${esc(fmtHostBytes(memOther))}</li>
            <li><span class="host-legend__dot host-legend__dot--free"></span>空闲 ${esc(fmtHostBytes(memory.free_bytes))}</li>
            <li><span class="host-legend__dot host-legend__dot--total"></span>总内存 ${esc(fmtHostBytes(memTotal))}</li>
          </ul>
        </section>
        <section class="host-cell">
          <header class="host-cell__head"><h3>运行进程</h3><span class="pill pill--accent" data-host="pid">PID ${Number(process.pid) || 0}</span></header>
          <dl class="host-rows">
            <div class="host-rows__row"><dt>工作集 (RSS)</dt><dd data-host="rss">${esc(fmtHostBytes(process.rss_bytes))}</dd></div>
            <div class="host-rows__row"><dt>Go 堆内存</dt><dd data-host="heap">${esc(fmtHostBytes(process.heap_alloc_bytes))} / ${esc(fmtHostBytes(process.heap_sys_bytes))}</dd></div>
            <div class="host-rows__row"><dt>协程 · GC</dt><dd data-host="goroutines">${Number(process.goroutines) || 0} 协程 · ${Number(process.num_gc) || 0} 次 GC</dd></div>
          </dl>
        </section>
      </div>
    </section>`;
  }

  // 局部刷新：只改数字、SVG 宽度与 data-heat，不重建整卡、不重播入场动画、不抢焦点。
  function patchHostCard(snapshot) {
    if (!snapshot) return;
    const root = ROOT.querySelector('#view-root');
    if (!root || root.dataset.renderedView !== 'overview') return;
    const card = root.querySelector('[data-board-card="host"]');
    if (!card) return;
    const cpu = snapshot.cpu || {};
    const memory = snapshot.memory || {};
    const process = snapshot.process || {};
    const setText = (selector, value) => {
      const el = card.querySelector(selector);
      if (el) el.textContent = value;
    };
    const usage = Number(cpu.usage_percent) || 0;
    const memTotal = Number(memory.total_bytes) || 0;
    const memOther = Number(memory.other_used_bytes) || 0;
    const procRSS = Number(memory.process_rss_bytes) || 0;
    setText('[data-host="cpu-percent"]', hostPercentText(usage));
    setText('[data-host="mem-percent"]', hostPercentText(Number(memory.usage_percent) || 0));
    setText('[data-host="pid"]', `PID ${Number(process.pid) || 0}`);
    setText('[data-host="rss"]', fmtHostBytes(process.rss_bytes));
    setText('[data-host="heap"]', `${fmtHostBytes(process.heap_alloc_bytes)} / ${fmtHostBytes(process.heap_sys_bytes)}`);
    setText('[data-host="goroutines"]', `${Number(process.goroutines) || 0} 协程 · ${Number(process.num_gc) || 0} 次 GC`);
    const fill = card.querySelector('.host-bar__fill');
    if (fill) fill.setAttribute('width', Math.max(0, Math.min(100, usage)).toFixed(2));
    const procRect = card.querySelector('.host-bar__proc');
    const otherRect = card.querySelector('.host-bar__other');
    if (procRect && otherRect) {
      const proc = memTotal > 0 ? (procRSS / memTotal) * 100 : 0;
      const other = memTotal > 0 ? (memOther / memTotal) * 100 : 0;
      procRect.setAttribute('width', Math.max(0, Math.min(100, proc)).toFixed(2));
      otherRect.setAttribute('x', Math.max(0, Math.min(100, proc)).toFixed(2));
      otherRect.setAttribute('width', Math.max(0, Math.min(100 - proc, other)).toFixed(2));
    }
    const perCore = Array.isArray(cpu.per_core_percent) ? cpu.per_core_percent : [];
    Array.from(card.querySelectorAll('.host-core')).forEach((cell, index) => {
      const percent = Number(perCore[index]) || 0;
      cell.setAttribute('data-heat', String(hostHeatLevel(percent)));
      cell.setAttribute('title', `核心 ${index} · ${percent.toFixed(1)}%`);
    });
  }

  // 独立轻量刷新：只打 /api/host，不触发 go-render 探活，也不重绘整页。
  let hostRefreshBusy = false;

  async function refreshHost() {
    if (hostRefreshBusy) return null;
    hostRefreshBusy = true;
    const button = ROOT.querySelector('[data-action="host-refresh"]');
    if (button) button.classList.add('is-loading');
    try {
      const data = await api('/api/host');
      if (state.overview) state.overview.host = data;
      patchHostCard(data);
      return data;
    } catch (error) {
      if (error && error.status !== 401) showToast('主机资源刷新失败。', 'warn', 2600);
      return null;
    } finally {
      hostRefreshBusy = false;
      const again = ROOT.querySelector('[data-action="host-refresh"]');
      if (again) again.classList.remove('is-loading');
    }
  }

  function boardToolbarHTML() {
    if (!boardState.editing) return '';
    const hidden = board.hidden;
    const chips = hidden.length
      ? hidden.map((id) => `<button class="board-hidden__chip" type="button" data-action="board-show" data-board-id="${id}">${esc(boardTitle(id))} · 显示</button>`).join('')
      : '<span class="board-hidden__empty">无</span>';
    return `<div class="board-hidden-bar" id="ov-board-hidden">
      <span class="board-hidden__label">已隐藏</span>${chips}
      <span class="board-hidden__hint">可拖拽卡片或用 ↑ ↓ ← → 调序；标题直接改写，失焦自动保存。</span>
    </div>`;
  }

  function boardGuardHTML(kind) {
    const label = kind === 'pulse' ? '状态卡' : '面板卡';
    return `<div class="panel board-guard" data-audit-card>
      <strong>所有${label}已隐藏</strong>
      <span>点此显示全部，或恢复默认看板。</span>
      <div class="board-guard__actions">
        <button class="btn btn--small" type="button" data-action="board-show-all">显示全部</button>
        <button class="btn btn--small btn--ghost" type="button" data-action="board-reset">恢复默认</button>
      </div>
    </div>`;
  }

  function renderBoardTopbar() {
    const host = ROOT.querySelector('#topbar-board');
    if (!host) return;
    if (state.view !== 'overview') {
      host.innerHTML = '';
      return;
    }
    host.innerHTML = boardState.editing
      ? `<button class="btn btn--small" type="button" data-action="board-done">完成编辑</button>
        <button class="btn btn--small btn--ghost" type="button" data-action="board-reset">恢复默认</button>`
      : '<button class="btn btn--small" type="button" data-action="board-edit">编辑看板</button>';
  }

  // 阶段 P：看板 FLIP。First 记录坐标 → mutate 重绘 → Invert & Play 用
  // Web Animations API 驱动 transform / opacity（不触碰任何内联样式）。
  function prefersReducedMotion() {
    return Boolean(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  }

  function flipOverviewChange(mutateAndRender) {
    const root = ROOT.querySelector('#view-root');
    if (!root || prefersReducedMotion()) {
      mutateAndRender();
      return;
    }
    const before = new Map();
    root.querySelectorAll('[data-board-card]').forEach((el) => {
      before.set(el.dataset.boardCard, el.getBoundingClientRect());
    });
    mutateAndRender();
    const after = ROOT.querySelector('#view-root');
    if (!after) return;
    after.querySelectorAll('[data-board-card]').forEach((el) => {
      const id = el.dataset.boardCard;
      const rect = el.getBoundingClientRect();
      const prev = before.get(id);
      if (!prev) {
        // 新出现（board-show / board-show-all）：缩放淡入。
        el.animate(
          [{ opacity: 0, transform: 'scale(0.94) translateY(8px)' }, { opacity: 1, transform: 'none' }],
          { duration: 240, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' },
        );
        return;
      }
      const dx = prev.left - rect.left;
      const dy = prev.top - rect.top;
      if (Math.abs(dx) < 1 && Math.abs(dy) < 1) return;
      el.animate(
        [{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'translate(0, 0)' }],
        { duration: 280, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' },
      );
    });
  }

  function handleBoardAction(action, el) {
    const id = el && el.dataset ? (el.dataset.boardId || '') : '';
    if (action === 'board-edit') {
      setBoardEditing(true);
      renderOverview();
      return;
    }
    if (action === 'board-done') {
      setBoardEditing(false);
      renderOverview();
      return;
    }
    if (action === 'board-reset') {
      flipOverviewChange(() => {
        resetBoard();
        renderOverview();
      });
      return;
    }
    if (action === 'board-show-all') {
      flipOverviewChange(() => {
        showAllCards();
        renderOverview();
      });
      return;
    }
    if (action === 'board-hide') {
      flipOverviewChange(() => {
        hideCard(id);
        renderOverview();
      });
      return;
    }
    if (action === 'board-show') {
      flipOverviewChange(() => {
        showCard(id);
        renderOverview();
      });
      return;
    }
    if (action === 'board-move') {
      flipOverviewChange(() => {
        moveCard(id, el.dataset.boardDir);
        renderOverview();
      });
      return;
    }
    if (action === 'board-metric') {
      setBoardMetric(id, el.dataset.metric);
      renderOverview();
      const card = ROOT.querySelector(`[data-board-card="${id}"]`);
      if (card && !prefersReducedMotion()) {
        [card.querySelector('.pulse-card__value'), card.querySelector('.pulse-card__meta')].forEach((node) => {
          if (!node) return;
          node.animate(
            [{ opacity: 0.45, transform: 'translateY(4px)' }, { opacity: 1, transform: 'none' }],
            { duration: 220, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' },
          );
        });
      }
    }
  }

  function clearDragClasses(root) {
    root.querySelectorAll('.board-card.is-drag-over, .board-card.is-dragging').forEach((node) => {
      node.classList.remove('is-drag-over', 'is-dragging');
    });
  }

  // 拖拽排序：全部通过 class 与 dataset 实现，不写任何内联样式。
  function bindBoardDrag(root) {
    if (root.dataset.boardBound === '1') return;
    root.dataset.boardBound = '1';
    root.addEventListener('dragstart', (event) => {
      if (!boardState.editing) return;
      const card = event.target.closest('[data-board-card]');
      if (!card) return;
      boardState.dragId = card.dataset.boardCard;
      boardState.dragGroup = card.dataset.boardGroup;
      card.classList.add('is-dragging');
      if (event.dataTransfer) {
        event.dataTransfer.effectAllowed = 'move';
        event.dataTransfer.setData('text/plain', `${boardState.dragGroup}:${boardState.dragId}`);
      }
    });
    root.addEventListener('dragover', (event) => {
      if (!boardState.editing || !boardState.dragId) return;
      const card = event.target.closest('[data-board-card]');
      if (!card || card.dataset.boardGroup !== boardState.dragGroup) return;
      event.preventDefault();
      clearDragClasses(root);
      card.classList.add('is-drag-over');
    });
    root.addEventListener('drop', (event) => {
      if (!boardState.editing || !boardState.dragId) return;
      const card = event.target.closest('[data-board-card]');
      if (!card) return;
      event.preventDefault();
      const targetId = card.dataset.boardCard;
      if (card.dataset.boardGroup === boardState.dragGroup && targetId && targetId !== boardState.dragId) {
        flipOverviewChange(() => {
          reorderTo(boardState.dragGroup, boardState.dragId, targetId);
          saveBoard();
          boardState.dragId = '';
          boardState.dragGroup = '';
          renderOverview();
        });
      }
      clearDragClasses(root);
    });
    root.addEventListener('dragend', () => {
      boardState.dragId = '';
      boardState.dragGroup = '';
      clearDragClasses(root);
    });
  }

  // ---------------------------------------------------------------------
  // 原有总览渲染
  // ---------------------------------------------------------------------

  async function loadOverview(options = {}) {
    const data = await api('/api/overview');
    state.overview = data;
    if (options.render !== false && state.view === 'overview' && !state.config) {
      const root = ROOT.querySelector('#view-root');
      if (options.patch && root && root.dataset.renderedView === 'overview') patchOverview();
      else renderOverview();
    }
  }

  function metricCard(label, value, meta, icon, tone = '') {
    return `<article class="pulse-card ${tone}" data-audit-card>
      <div class="pulse-card__top"><span class="pulse-card__icon">${icon}</span></div>
      <p class="pulse-card__label">${esc(label)}</p>
      <p class="pulse-card__value">${value}</p>
      <p class="pulse-card__meta">${meta}</p>
    </article>`;
  }

  function overviewModel() {
    const data = state.overview || {};
    const onebot = data.onebot || {};
    const dispatcher = data.dispatcher || {};
    const render = data.render || {};
    const plugins = data.plugins || { running: 0, ids: [] };
    const accounts = Array.isArray(data.accounts) ? data.accounts : [];
    const stats = data.trigger_stats || { plugins: {} };
    const probe = data.render_probe || null;
    const host = data.host || null;
    const dropped = num(dispatcher.dropped_total);
    const online = Boolean(onebot.connected);
    const now = new Date();
    const statEntries = Array.isArray(plugins.ids) ? plugins.ids : [];
    const statModules = statEntries.filter((id) => !PLUGIN_SHARED_IDS.includes(id));
    return {
      data, onebot, dispatcher, render, plugins, accounts, stats, probe, host, dropped, online,
      now,
      clock: now.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' }),
      date: now.toLocaleDateString('zh-CN', { month: 'long', day: 'numeric', weekday: 'long' }),
      statEntries,
      statModules,
      triggerData: buildTriggerData(stats),
      systemPreview: buildSystemPreview(),
      renderOK: probe && probe.ok,
    };
  }

  function heroMetaHTML(model) {
    return `<span class="pill ${model.online ? 'pill--good' : 'pill--bad'}"><span class="pill__dot"></span>${model.online ? 'ONEBOT ONLINE' : 'ONEBOT OFFLINE'}</span>
      <span class="pill"><span class="pill__dot"></span>${fmtInt(model.plugins.running)} / ${fmtInt(model.statModules.length)} PLUGINS</span>
      <span class="pill"><span class="pill__dot"></span>${model.renderOK ? 'RENDER OK' : (model.probe ? 'RENDER DEGRADED' : 'RENDER 未探活')}</span>`;
  }

  function pulseCardsHTML(model) {
    return visiblePulse().map((id) => pulseCardHTML(id, model)).join('');
  }

  function alertHTML(model) {
    if (model.dropped <= 0) return '';
    return `<div class="alert-note">${ICONS.alert}<span><strong>事件队列出现丢弃。</strong> 已丢弃 ${fmtInt(model.dropped)} 条，请检查 queue_size 与 handler_timeout；该计数只在只读快照中暴露。</span></div>`;
  }

  function triggerBodyHTML(model) {
    const stats = model.stats;
    const triggerData = model.triggerData;
    return `<div class="stat-strip">
      <div class="stat-cell stat-cell--accent"><span class="stat-cell__value">${fmtInt(stats.triggered_total)}</span><span class="stat-cell__label">触发总数</span></div>
      <div class="stat-cell stat-cell--bad"><span class="stat-cell__value">${fmtInt(stats.failed_total)}</span><span class="stat-cell__label">执行失败</span></div>
      <div class="stat-cell stat-cell--warn"><span class="stat-cell__value">${fmtInt(stats.denied_total)}</span><span class="stat-cell__label">权限拒绝</span></div>
      <div class="stat-cell"><span class="stat-cell__value">${fmtInt(stats.cooldown_total)}</span><span class="stat-cell__label">冷却命中</span></div>
    </div>
    ${triggerData.total > 0 ? `<div class="chart-wrap">
      <div class="rank-list">
        ${triggerData.rows.map((row) => `<div class="rank-row">
          <span class="rank-name">${esc(row.name)}</span>
          <progress class="rank-track" max="${triggerData.total}" value="${row.count}" aria-label="${esc(row.name)} 触发 ${row.count} 次"></progress>
          <span class="rank-count">${fmtInt(row.count)}</span>
        </div>`).join('')}
      </div>
      <div class="donut" role="img" aria-label="插件触发分布">
        <svg viewBox="0 0 152 152" aria-hidden="true">
          <circle class="donut__ring" cx="76" cy="76" r="54" pathLength="100"></circle>
          ${triggerData.segments.map((segment, index) => `<circle class="donut__seg donut__seg--${index % 5}" cx="76" cy="76" r="54" pathLength="100" stroke-dasharray="${segment.percent} ${100 - segment.percent}" stroke-dashoffset="${-segment.offset}"></circle>`).join('')}
        </svg>
        <div class="donut__center"><span class="donut__total">${fmtInt(stats.triggered_total)}</span><span class="donut__label">TRIGGERS</span></div>
      </div>
      <div class="legend">
        ${triggerData.segments.map((segment, index) => `<span class="legend__item"><span class="legend__dot legend__dot--${index % 5}"></span>${esc(segment.label)}</span>`).join('')}
      </div>
    </div>` : `<div class="empty-state"><strong>还没有指令记录</strong><span>命中规则的指令被处理后，这里会出现统计。</span></div>`}`;
  }

  function accountListHTML(model) {
    if (!model.accounts.length) {
      return `<div class="empty-state"><strong>没有账号路由</strong><span>当前装配没有可报告的 OneBot 账号。</span></div>`;
    }
    return model.accounts.map((account) => `<div class="account-pill ${account.online ? 'is-online' : ''}">
      <span class="account-pill__dot" aria-hidden="true"></span>
      <span class="account-pill__id">${esc(account.account_id || '***')}</span>
      <span class="account-pill__state">${account.online ? 'ONLINE' : 'OFFLINE'}</span>
    </div>`).join('');
  }

  function boundaryStatsHTML(model) {
    const preview = model.systemPreview;
    return `<div class="boundary-fact"><strong>${preview.count}</strong><span>白名单条目</span></div>
      <div class="boundary-fact boundary-fact--warn"><strong>${preview.restart}</strong><span>需重启</span></div>
      <div class="boundary-fact"><strong>${fmtInt(model.statModules.length)}</strong><span>已加载插件</span></div>
      <div class="boundary-fact"><strong>${fmtInt(model.accounts.length)}</strong><span>账号路由</span></div>`;
  }

  function systemRowsHTML(preview) {
    if (!preview.rows.length) {
      return `<div class="empty-state"><strong>暂无系统条目</strong><span>系统配置白名单为空。</span></div>`;
    }
    return `<div>${preview.rows.map((entry) => `<div class="system-entry system-entry--preview">
      <span class="system-entry__key">${esc(entry.key)}</span>
      <span class="system-entry__value">${esc(entry.value)}</span>
      ${entry.restart_required ? '<span class="badge badge--restart badge--compact">需重启</span>' : ''}
    </div>`).join('')}</div>`;
  }

  function pluginGroupLabelForId(id) {
    const suite = suiteForPluginId(id);
    if (suite) return PLUGIN_SUITES[suite].title;
    return PLUGIN_TITLES[id] || id || '扩展插件';
  }

  function pluginGroupKeys(entries) {
    const groups = [];
    const seen = new Set();
    for (const id of entries) {
      const suite = suiteForPluginId(id);
      const key = suite ? `suite:${suite}` : `plugin:${id}`;
      if (seen.has(key)) continue;
      seen.add(key);
      groups.push({ key, orderKey: suite || id, label: pluginGroupLabelForId(id) });
    }
    groups.sort((a, b) => {
      const ai = PLUGIN_GROUP_ORDER.indexOf(a.orderKey);
      const bi = PLUGIN_GROUP_ORDER.indexOf(b.orderKey);
      return (ai < 0 ? Number.MAX_SAFE_INTEGER : ai) - (bi < 0 ? Number.MAX_SAFE_INTEGER : bi)
        || a.label.localeCompare(b.label);
    });
    return groups;
  }

  function pluginChipsHTML(entries) {
    const names = pluginGroupKeys(entries).map((group) => group.label);
    if (!names.length) names.push('没有运行插件');
    const shown = names.slice(0, 8);
    return `${shown.map((name) => `<span class="chip chip--accent">${esc(name)}</span>`).join('')}
      ${names.length > shown.length ? `<span class="chip">+${names.length - shown.length}</span>` : ''}`;
  }

  function pluginOverviewSummary(entries) {
    return `<strong>${pluginGroupKeys(entries).length}</strong> 个插件组 · <strong>${fmtInt(entries.length)}</strong> 个运行模块 · <strong>${PLUGIN_SHARED_IDS.length}</strong> 项共享配置`;
  }

  function renderOverview() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    if (!state.overview) {
      root.dataset.renderedView = '';
      root.innerHTML = errorPanel('总览数据尚未载入。');
      return;
    }
    const model = overviewModel();
    root.dataset.renderedView = 'overview';
    if (boardState.justEntered) root.classList.add('is-board-enter');
    else root.classList.remove('is-board-enter');
    boardState.justEntered = false;
    const pulse = visiblePulse();
    const left = visibleLeft();
    const right = visibleRight();
    const pulseCols = Math.max(1, Math.min(4, pulse.length));
    const boardCols = left.length && right.length ? 2 : 1;
    const boardHTML = (left.length + right.length)
      ? `<div class="split-grid" data-cols="${boardCols}">
          <div class="stack">${left.map((id) => panelCardHTML(id, model)).join('')}</div>
          <div class="stack">${right.map((id) => panelCardHTML(id, model)).join('')}</div>
        </div>`
      : boardGuardHTML('panel');
    // 主机资源卡整块放在主体区上方或下方，默认在下方，编辑态可一键切换。
    const hostCard = visibleHost() ? hostCardHTML(model) : '';
    const hostTop = hostCard && board.hostPosition === 'top' ? hostCard : '';
    const hostBottom = hostCard && board.hostPosition !== 'top' ? hostCard : '';
    root.innerHTML = `
      <section class="panel hero hero--compact" data-audit-card>
        <div class="hero__main">
          <div class="hero__kicker">
            <p class="eyebrow"><span data-theme-kicker>${esc(THEME_META[state.theme].kicker)}</span> / ${esc(state.revision ? `REV ${state.revision}` : 'LOCAL')} <span class="hero__kicker-date">· <span id="ov-date">${esc(model.date)}</span></span></p>
          </div>
          <div class="hero__headline">
            <h2>${esc(greeting())}，<em>音无</em>正在运行。</h2>
            <div class="hero__side" aria-label="本机时钟与运行时长">
              <div class="hero__clock" id="ov-clock">${esc(model.clock)}</div>
              <div class="hero__uptime"><span>UPTIME</span><strong id="ov-uptime">${esc(fmtDuration(model.data.uptime_seconds))}</strong></div>
            </div>
          </div>
          <div class="hero__meta" id="ov-hero-meta">${heroMetaHTML(model)}</div>
        </div>
      </section>

      ${boardToolbarHTML()}
      ${pulse.length ? `<div class="pulse-grid" id="ov-pulse-grid" data-cols="${pulseCols}">${pulse.map((id) => pulseCardHTML(id, model)).join('')}</div>` : boardGuardHTML('pulse')}
      <div id="ov-alert">${alertHTML(model)}</div>

      ${hostTop}
      ${boardHTML}
      ${hostBottom}`;
    bindBoardDrag(root);
    renderBoardTopbar();
  }

  function patchOverview() {
    if (!state.overview) return;
    const root = ROOT.querySelector('#view-root');
    if (!root || root.dataset.renderedView !== 'overview') return;
    // 看板编辑态或焦点在标题输入框时，绝不覆写 DOM：只更新内存态数据，
    // 退出编辑态后再整体刷新，避免丢焦点、丢输入、拖拽被打断。
    if (boardState.editing || boardHasFocus()) return;
    const model = overviewModel();
    const setText = (selector, value) => {
      const el = ROOT.querySelector(selector);
      if (el) el.textContent = value;
    };
    setText('#ov-date', model.date);
    setText('#ov-clock', model.clock);
    setText('#ov-uptime', fmtDuration(model.data.uptime_seconds));
    const replacements = {
      '#ov-hero-meta': heroMetaHTML(model),
      '#ov-pulse-grid': pulseCardsHTML(model),
      '#ov-alert': alertHTML(model),
      '#ov-trigger-body': triggerBodyHTML(model),
      '#ov-boundary-stats': boundaryStatsHTML(model),
      '#ov-account-list': accountListHTML(model),
      '#ov-system-rows': systemRowsHTML(model.systemPreview),
      '#ov-plugin-summary': pluginOverviewSummary(model.statModules),
      '#ov-plugin-chips': pluginChipsHTML(model.statModules),
    };
    Object.entries(replacements).forEach(([selector, html]) => {
      const el = ROOT.querySelector(selector);
      if (el) el.innerHTML = html;
    });
  }

  function buildTriggerData(stats) {
    const entries = Object.entries(stats.plugins || {})
      .map(([name, count]) => ({ name, count: num(count) }))
      .filter((item) => item.count > 0)
      .sort((a, b) => b.count - a.count || a.name.localeCompare(b.name));
    const total = entries.reduce((sum, item) => sum + item.count, 0);
    const rows = entries.slice(0, 5);
    const top = entries.slice(0, 4);
    const other = entries.slice(4).reduce((sum, item) => sum + item.count, 0);
    if (other > 0) top.push({ name: '其他插件', count: other });
    let offset = 0;
    const segments = top.map((item) => {
      const percent = total > 0 ? (item.count / total) * 100 : 0;
      const segment = { label: item.name, percent, offset };
      offset += percent;
      return segment;
    });
    return { total, rows, segments };
  }

  function buildSystemPreview() {
    if (!state.system || !Array.isArray(state.system.entries)) {
      return { count: 0, restart: 0, rows: [] };
    }
    const entries = state.system.entries;
    const keys = ['control.listen', 'onebot.url', 'render.url', 'storage.backend'];
    const rows = keys.map((key) => entries.find((entry) => entry.key === key)).filter(Boolean).map((entry) => ({
      key: entry.key,
      value: formatSystemValue(entry.value, entry.secret),
      restart_required: Boolean(entry.restart_required),
    }));
    return { count: entries.length, restart: num(state.system.restart_required_count), rows };
  }

export {
  BOARD_KEY,
  BOARD_VERSION,
  BOARD_TITLE_MAX,
  prefersReducedMotion,
  flipOverviewChange,
  PULSE_IDS,
  PANEL_IDS,
  PULSE_DEFAULTS,
  PANEL_DEFAULTS,
  HOST_DEFAULTS,
  HOST_CARD_ID,
  HOST_POSITIONS,
  HOST_DEFAULT_POSITION,
  METRIC_OPTIONS,
  boardState,
  defaultBoard,
  sanitizeBoard,
  loadBoard,
  saveBoard,
  boardTitle,
  boardMetric,
  setBoardTitle,
  commitBoardTitle,
  setBoardMetric,
  hideCard,
  showCard,
  showAllCards,
  moveCard,
  resetBoard,
  setBoardEditing,
  exitBoardEdit,
  boardEditing,
  renderBoardTopbar,
  handleBoardAction,
  visiblePulse,
  visibleLeft,
  visibleRight,
  visibleHost,
  boardHasFocus,
  loadOverview,
  metricCard,
  overviewModel,
  heroMetaHTML,
  pulseCardsHTML,
  alertHTML,
  triggerBodyHTML,
  accountListHTML,
  boundaryStatsHTML,
  systemRowsHTML,
  pluginGroupLabelForId,
  pluginGroupKeys,
  pluginChipsHTML,
  pluginOverviewSummary,
  hostHeatLevel,
  hostPercentText,
  fmtHostBytes,
  hostCardHTML,
  patchHostCard,
  refreshHost,
  renderOverview,
  patchOverview,
  buildTriggerData,
  buildSystemPreview,
};
