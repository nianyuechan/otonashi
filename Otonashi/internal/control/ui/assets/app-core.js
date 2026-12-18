import { enterApp, stopPolling } from './app.js';
import { stopLogsPolling, resetLogsState } from './app-view-logs.js';

  const ROOT = document.getElementById('root');
  const SESSION_PATH = '/api/auth/session';
  const LOGIN_PATH = '/api/auth/login';
  const LOGOUT_PATH = '/api/auth/logout';
  const BACKGROUND_PATH = '/api/background';
  const FALLBACK_PORTRAIT_SRC = '/assets/control-bg.webp';
  const PORTRAIT_EL = document.querySelector('.ambient__portrait');
  const VIEW_META = {
    overview: { title: '总览', sub: '本机回环 · 运行态、账号路由与触发统计', nav: 'overview' },
    wizard: { title: '首次向导', sub: '配置 OneBot 与渲染服务 · 保存后需重启生效', nav: 'wizard' },
    plugins: { title: '插件与配置', sub: '运行时启停与分组配置', nav: 'plugins' },
    help: { title: '帮助', sub: '指令总览 · 只读渲染', nav: 'help' },
    system: { title: '系统配置', sub: '只读白名单 · 变更需重启生效', nav: 'system' },
    diagnostics: { title: '环境体检', sub: '只读检查 · 仅探测本机服务', nav: 'diagnostics' },
    logs: { title: '运行日志', sub: '进程内存运行日志（已脱敏 · 只读）', nav: 'logs' },
  };
  const GROUP_ORDER_NOTE = '覆盖顺序：default → 账号:default → 群号 → 账号:群号';
  const ATMOSPHERE_KEY = 'otonashi.control.atmosphere';
  const THEME_KEY = 'otonashi.control.theme';
  const SIDEBAR_KEY = 'otonashi.control.sidebar';
  const THEME_META = {
    mist: { kicker: 'MIST GLASS WORKSPACE', footer: '冰瓷雾白控制面', color: '#F3F5FC' },
    midnight: { kicker: 'MIDNIGHT WORKSPACE', footer: '深夜雾靛控制面', color: '#13162B' },
  };
  const LOGIN_CODE_ERROR = '一次性登录链接无效或已过期，请私聊 Bot 发送「#音无登录」重新获取，或手动输入 control.token。';

  const state = {
    authenticated: false,
    expiresAt: '',
    view: 'overview',
    overview: null,
    plugins: null,
    help: null,
    system: null,
    wizard: null,
    systemQuery: '',
    revision: 0,
    filters: { query: '', mode: 'all', layout: 'suite', expanded: {} },
    config: null,
    polling: null,
    pollBusy: false,
    loading: false,
    theme: readTheme(),
    atmosphere: readAtmosphere(),
    sidebar: readSidebar(),
    bgNonce: 0,
    bgLoaded: false,
    bgLoading: false,
  };

  function readTheme() {
    try {
      return window.localStorage.getItem(THEME_KEY) === 'midnight' ? 'midnight' : 'mist';
    } catch {
      return 'mist';
    }
  }

  function readAtmosphere() {
    try {
      return window.localStorage.getItem(ATMOSPHERE_KEY) === 'clean' ? 'clean' : 'art';
    } catch {
      return 'art';
    }
  }

  function readSidebar() {
    try {
      return window.localStorage.getItem(SIDEBAR_KEY) === 'collapsed' ? 'collapsed' : 'expanded';
    } catch {
      return 'expanded';
    }
  }

  // 折叠态只由 html[data-sidebar] 驱动 CSS，零内联 style；移动端媒体查询会忽略它。
  function applySidebar() {
    document.documentElement.dataset.sidebar = state.sidebar;
    ROOT.querySelectorAll('[data-action="sidebar-toggle"]').forEach((button) => {
      const collapsed = state.sidebar === 'collapsed';
      const label = collapsed ? '展开侧栏' : '收起侧栏';
      button.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
      button.setAttribute('aria-label', label);
      button.setAttribute('title', label);
      const icon = button.querySelector('[data-role="sidebar-icon"]');
      if (icon) icon.innerHTML = collapsed ? ICONS.sidebarOpen : ICONS.sidebar;
    });
  }

  function setSidebar(mode) {
    const next = mode === 'collapsed' ? 'collapsed' : 'expanded';
    if (next === state.sidebar) return;
    state.sidebar = next;
    try {
      window.localStorage.setItem(SIDEBAR_KEY, state.sidebar);
    } catch {
      // localStorage can be disabled; the in-memory choice still applies.
    }
    applySidebar();
    markSidebarMorphing();
  }

  // 动画窗口标记：收放期间停掉右侧卡片的无关竞争过渡，并在动画结束后清理。
  let sidebarMorphTimer = 0;
  let sidebarMorphEnd = null;

  function clearSidebarMorphing() {
    if (sidebarMorphEnd) {
      sidebarMorphEnd.sidebar.removeEventListener('transitionend', sidebarMorphEnd.handler);
      sidebarMorphEnd = null;
    }
    document.documentElement.dataset.sidebarMorphing = '';
    window.clearTimeout(sidebarMorphTimer);
    sidebarMorphTimer = 0;
  }

  function markSidebarMorphing() {
    const sidebar = ROOT.querySelector('.sidebar');
    clearSidebarMorphing();
    if (!sidebar) return;
    document.documentElement.dataset.sidebarMorphing = '1';
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      // 减动效下 transition 只有 0.01ms，不必等待长定时器；下一任务立即收口。
      sidebarMorphTimer = window.setTimeout(clearSidebarMorphing, 0);
      return;
    }
    const onEnd = (event) => {
      // 只认侧栏自身的过渡，防止子元素过渡冒泡提前清理。
      if (event.target !== sidebar) return;
      clearSidebarMorphing();
    };
    sidebarMorphEnd = { sidebar, handler: onEnd };
    sidebar.addEventListener('transitionend', onEnd);
    // 以侧栏自身的最长 transition-duration + delay 为窗口上界，留 80ms 余量；
    // transitionend 丢失、快速反向或属性未变化时也不会回到 900ms 的粗兜底。
    const style = window.getComputedStyle(sidebar);
    const durations = style.transitionDuration.split(',').map((value) => parseFloat(value) || 0);
    const delays = style.transitionDelay.split(',').map((value) => parseFloat(value) || 0);
    const count = Math.max(durations.length, delays.length);
    let windowMs = 0;
    for (let i = 0; i < count; i += 1) {
      const duration = durations[i % durations.length] || 0;
      const delay = delays[i % delays.length] || 0;
      windowMs = Math.max(windowMs, (duration + delay) * 1000);
    }
    sidebarMorphTimer = window.setTimeout(clearSidebarMorphing, windowMs + 80);
  }

  function toggleSidebar() {
    setSidebar(state.sidebar === 'collapsed' ? 'expanded' : 'collapsed');
  }

  function updatePortraitOrientation() {
    if (!PORTRAIT_EL) return;
    const { naturalWidth, naturalHeight } = PORTRAIT_EL;
    const orient = naturalWidth > 0 && naturalHeight > 0 && naturalWidth > naturalHeight * 1.12
      ? 'landscape'
      : 'portrait';
    PORTRAIT_EL.dataset.orient = orient;
    document.body.dataset.portraitOrient = orient;
    detectPortraitAura();
  }

  function applyAura(aura) {
    const next = ['cool', 'lavender', 'warm', 'aqua'].includes(aura) ? aura : 'cool';
    document.documentElement.dataset.aura = next;
  }

  function detectPortraitAura() {
    if (!PORTRAIT_EL || !PORTRAIT_EL.naturalWidth || !PORTRAIT_EL.naturalHeight) {
      applyAura('cool');
      return;
    }
    try {
      const canvas = document.createElement('canvas');
      canvas.width = 24;
      canvas.height = 24;
      const context = canvas.getContext('2d', { willReadFrequently: true });
      if (!context) {
        applyAura('cool');
        return;
      }
      context.drawImage(PORTRAIT_EL, 0, 0, canvas.width, canvas.height);
      const pixels = context.getImageData(0, 0, canvas.width, canvas.height).data;
      let red = 0;
      let green = 0;
      let blue = 0;
      let weight = 0;
      for (let index = 0; index < pixels.length; index += 4) {
        const alpha = pixels[index + 3] / 255;
        if (alpha < 0.12) continue;
        red += pixels[index] * alpha;
        green += pixels[index + 1] * alpha;
        blue += pixels[index + 2] * alpha;
        weight += alpha;
      }
      if (weight < 1) {
        applyAura('cool');
        return;
      }
      red /= weight;
      green /= weight;
      blue /= weight;
      const warm = red - blue > 12 && red - green > 6;
      const lavender = red > green + 4 && blue > green + 8 && red > blue - 8;
      const aqua = blue > red + 8 && green > red + 2;
      applyAura(warm ? 'warm' : (lavender ? 'lavender' : (aqua ? 'aqua' : 'cool')));
    } catch {
      applyAura('cool');
    }
  }

  function setBackgroundSwapLoading(loading) {
    state.bgLoading = loading;
    if (PORTRAIT_EL) PORTRAIT_EL.classList.toggle('is-switching', loading);
    ROOT.querySelectorAll('[data-action="background-next"]').forEach((button) => {
      button.disabled = loading || state.atmosphere !== 'art';
      button.classList.toggle('is-loading', loading);
    });
  }

  function bindPortraitEvents() {
    if (!PORTRAIT_EL) return;
    PORTRAIT_EL.addEventListener('load', () => {
      updatePortraitOrientation();
      setBackgroundSwapLoading(false);
    });
    PORTRAIT_EL.addEventListener('error', () => {
      setBackgroundSwapLoading(false);
      applyAura('cool');
      if (PORTRAIT_EL.dataset.fallbackApplied === '1') return;
      PORTRAIT_EL.dataset.fallbackApplied = '1';
      PORTRAIT_EL.dataset.orient = 'portrait';
      document.body.dataset.portraitOrient = 'portrait';
      PORTRAIT_EL.src = FALLBACK_PORTRAIT_SRC;
    });
    if (PORTRAIT_EL.complete && PORTRAIT_EL.naturalWidth > 0) {
      updatePortraitOrientation();
    }
  }

  function loadRuntimeBackground(force = false) {
    if (!PORTRAIT_EL || !state.authenticated || state.atmosphere !== 'art') return;
    if (!force && state.bgLoaded) return;
    state.bgLoaded = true;
    PORTRAIT_EL.dataset.fallbackApplied = '0';
    setBackgroundSwapLoading(true);
    state.bgNonce += 1;
    PORTRAIT_EL.src = `${BACKGROUND_PATH}?v=${Date.now()}-${state.bgNonce}`;
  }

  function resetPortraitToLogin() {
    state.bgLoaded = false;
    setBackgroundSwapLoading(false);
    applyAura('cool');
    if (!PORTRAIT_EL) return;
    PORTRAIT_EL.dataset.orient = 'portrait';
    document.body.dataset.portraitOrient = 'portrait';
    PORTRAIT_EL.dataset.fallbackApplied = '0';
    const current = PORTRAIT_EL.getAttribute('src') || '';
    if (current !== FALLBACK_PORTRAIT_SRC) {
      PORTRAIT_EL.src = FALLBACK_PORTRAIT_SRC;
    }
  }

  function applyTheme() {
    const meta = THEME_META[state.theme] || THEME_META.mist;
    document.documentElement.dataset.theme = state.theme;
    const themeColor = document.querySelector('meta[name="theme-color"]');
    if (themeColor) themeColor.setAttribute('content', meta.color);
    ROOT.querySelectorAll('[data-action="theme"]').forEach((button) => {
      const active = button.dataset.theme === state.theme;
      button.classList.toggle('is-active', active);
      button.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
    ROOT.querySelectorAll('[data-theme-kicker]').forEach((node) => {
      node.textContent = meta.kicker;
    });
    ROOT.querySelectorAll('[data-theme-footer]').forEach((node) => {
      node.textContent = meta.footer;
    });
    // 折叠态的图标快捷钮没有文字标签，状态只能落在 title / aria 上。
    ROOT.querySelectorAll('[data-action="theme-cycle"]').forEach((button) => {
      button.setAttribute('aria-label', '切换界面主题');
      button.setAttribute('title', state.theme === 'midnight' ? '当前：深夜夜间（点击切回雾白）' : '当前：雾白日间（点击切到深夜）');
      button.setAttribute('aria-pressed', state.theme === 'midnight' ? 'true' : 'false');
    });
  }

  // 主题切换的动效编排。
  //
  // 走 View Transitions API + WAAPI 的合成器路径：圆波由 ::view-transition-new(root)
  // 的 clipPath 驱动，既不写任何内联样式（严格 CSP），也不重算任何 backdrop-filter。
  // 旧的主题重叠层由 dataset.themeVt 临时冻结，保证新快照截到的是终态色彩与目标
  // 日月图标，而不是过渡的第 0 帧。

  // 当前正在进行的 View Transition（用于快速连点时跳过上一次）。
  let activeThemeTransition = null;
  // 降级通路的清理定时器。
  let themeFadeTimer = 0;

  function themeMotionReduced() {
    return Boolean(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  }

  // themeTransitionOrigin 读取点击源的视口中心；缺省回落视口中心。
  function themeTransitionOrigin(triggerEl) {
    const fallback = { x: window.innerWidth * 0.5, y: window.innerHeight * 0.5 };
    if (!triggerEl || typeof triggerEl.getBoundingClientRect !== 'function') return fallback;
    const rect = triggerEl.getBoundingClientRect();
    if (!rect || (rect.width === 0 && rect.height === 0)) return fallback;
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
  }

  function clearThemeFade() {
    if (themeFadeTimer) {
      window.clearTimeout(themeFadeTimer);
      themeFadeTimer = 0;
    }
    delete document.documentElement.dataset.themeFading;
  }

  // 降级通路：没有 View Transitions 时，用一次温和的交叉过渡代替径向圆波。
  function startThemeFade() {
    const root = document.documentElement;
    clearThemeFade();
    root.dataset.themeFading = '1';
    themeFadeTimer = window.setTimeout(() => {
      themeFadeTimer = 0;
      delete root.dataset.themeFading;
    }, 280);
  }

  function runThemeViewTransition(triggerEl) {
    const root = document.documentElement;
    // 快速连点：安全跳过上一次动画，并清掉可能残留的过渡状态。
    if (activeThemeTransition) {
      try {
        activeThemeTransition.skipTransition();
      } catch {
        // 跳过失败也要继续：新的一次切换同样要能播。
      }
      activeThemeTransition = null;
    }
    clearThemeFade();
    delete root.dataset.themeVt;

    const origin = themeTransitionOrigin(triggerEl);
    const endRadius = Math.hypot(
      Math.max(origin.x, window.innerWidth - origin.x),
      Math.max(origin.y, window.innerHeight - origin.y),
    );

    // 截帧冻结守卫：必须在 startViewTransition 之前挂上，
    // 否则新快照会截到各组件过渡的第 0 帧。
    root.dataset.themeVt = '1';

    let transition;
    try {
      transition = document.startViewTransition(() => {
        applyTheme();
      });
    } catch {
      delete root.dataset.themeVt;
      applyTheme();
      return;
    }
    activeThemeTransition = transition;

    transition.ready.then(() => {
      if (activeThemeTransition !== transition) return;
      if (typeof root.animate !== 'function') return;
      root.animate(
        {
          clipPath: [
            `circle(0px at ${origin.x}px ${origin.y}px)`,
            `circle(${endRadius}px at ${origin.x}px ${origin.y}px)`,
          ],
        },
        {
          duration: 460,
          easing: 'cubic-bezier(0.22, 1, 0.36, 1)',
          pseudoElement: '::view-transition-new(root)',
        },
      );
    }).catch(() => {
      // 新快照捕获失败也要把冻结守卫清掉，界面不能停在禁用过渡的状态。
      if (activeThemeTransition === transition) {
        activeThemeTransition = null;
        delete root.dataset.themeVt;
      }
    });

    transition.finished.catch(() => {}).finally(() => {
      if (activeThemeTransition !== transition) return;
      activeThemeTransition = null;
      delete root.dataset.themeVt;
    });
  }

  function setTheme(mode, triggerEl) {
    const next = mode === 'midnight' ? 'midnight' : 'mist';
    const changed = next !== state.theme;
    state.theme = next;
    try {
      window.localStorage.setItem(THEME_KEY, state.theme);
    } catch {
      // localStorage can be disabled; the in-memory choice still applies.
    }
    // 点已激活的主题：只同步状态，不重复播整屏闪动。
    if (!changed) {
      applyTheme();
      return;
    }
    // 降低动效偏好或页面不可见：直接切换，零动画零延迟。
    if (themeMotionReduced() || document.visibilityState === 'hidden') {
      applyTheme();
      return;
    }
    if (typeof document.startViewTransition !== 'function') {
      startThemeFade();
      applyTheme();
      return;
    }
    runThemeViewTransition(triggerEl);
  }

  function themeSwitch(extraClass = '') {
    const button = (mode, label) => `<button class="atmosphere-switch__btn ${state.theme === mode ? 'is-active' : ''}" type="button" data-action="theme" data-theme="${mode}" aria-pressed="${state.theme === mode}">${label}</button>`;
    return `<div class="atmosphere-switch atmosphere-switch--theme ${extraClass}" role="group" aria-label="界面主题">
      <span class="atmosphere-switch__label">界面主题</span>
      ${button('mist', '雾白')}
      ${button('midnight', '深夜')}
    </div>`;
  }

  function applyAtmosphere() {
    document.documentElement.dataset.atmosphere = state.atmosphere;
    ROOT.querySelectorAll('[data-action="atmosphere"]').forEach((button) => {
      const active = button.dataset.mode === state.atmosphere;
      button.classList.toggle('is-active', active);
      button.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
    ROOT.querySelectorAll('[data-action="background-next"]').forEach((button) => {
      button.disabled = state.bgLoading || state.atmosphere !== 'art';
      button.classList.toggle('is-loading', state.bgLoading);
    });
    ROOT.querySelectorAll('[data-action="atmosphere-cycle"]').forEach((button) => {
      button.setAttribute('aria-label', '切换背景氛围');
      button.setAttribute('title', state.atmosphere === 'clean' ? '背景氛围：纯净（点击切回立绘）' : '背景氛围：立绘（点击切到纯净）');
      button.setAttribute('aria-pressed', state.atmosphere === 'clean' ? 'true' : 'false');
    });
    if (state.authenticated && state.atmosphere === 'art' && !state.bgLoaded) {
      loadRuntimeBackground(false);
    }
  }

  function setAtmosphere(mode) {
    state.atmosphere = mode === 'clean' ? 'clean' : 'art';
    try {
      window.localStorage.setItem(ATMOSPHERE_KEY, state.atmosphere);
    } catch {
      // localStorage can be disabled; the in-memory choice still applies.
    }
    applyAtmosphere();
  }

  function backgroundSwapButton() {
    return `<button class="atmosphere-switch__btn atmosphere-switch__btn--swap sidebar__ambience-swap ${state.bgLoading ? 'is-loading' : ''}" type="button" data-action="background-next" title="从运势图床换一张背景" aria-label="换一幅背景" ${state.atmosphere !== 'art' || state.bgLoading ? 'disabled' : ''}>换一幅</button>`;
  }

  function atmosphereSwitch(extraClass = '') {
    return `<div class="atmosphere-switch ${extraClass}" role="group" aria-label="背景氛围">
      <span class="atmosphere-switch__label">背景氛围</span>
      <button class="atmosphere-switch__btn ${state.atmosphere === 'art' ? 'is-active' : ''}" type="button" data-action="atmosphere" data-mode="art" aria-pressed="${state.atmosphere === 'art'}">立绘</button>
      <button class="atmosphere-switch__btn ${state.atmosphere === 'clean' ? 'is-active' : ''}" type="button" data-action="atmosphere" data-mode="clean" aria-pressed="${state.atmosphere === 'clean'}">纯净</button>
    </div>`;
  }

  class ApiError extends Error {
    constructor(code, message, status, retryAfter) {
      super(message || '请求失败');
      this.name = 'ApiError';
      this.code = code || 'request_failed';
      this.status = status || 0;
      this.retryAfter = retryAfter || '';
    }
  }

  const ICONS = {
    overview: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="3" width="7" height="7" rx="1.6"/><rect x="14" y="3" width="7" height="7" rx="1.6"/><rect x="3" y="14" width="7" height="7" rx="1.6"/><rect x="14" y="14" width="7" height="7" rx="1.6"/></svg>',
    plugins: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 3v4M16 3v4"/><rect x="4" y="7" width="16" height="14" rx="3"/><path d="M9 13h6M12 10v6"/></svg>',
    system: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 15.2a3.2 3.2 0 1 0 0-6.4 3.2 3.2 0 0 0 0 6.4Z"/><path d="M19.4 15a1.7 1.7 0 0 0 .34 1.87l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06A1.7 1.7 0 0 0 15 19.36a1.7 1.7 0 0 0-1 1.55V21a2 2 0 1 1-4 0v-.09A1.7 1.7 0 0 0 9 19.36a1.7 1.7 0 0 0-1.87.34l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.7 1.7 0 0 0 4.64 15a1.7 1.7 0 0 0-1.55-1H3a2 2 0 1 1 0-4h.09A1.7 1.7 0 0 0 4.64 9a1.7 1.7 0 0 0-.34-1.87l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.7 1.7 0 0 0 9 4.64h.01a1.7 1.7 0 0 0 1-1.55V3a2 2 0 1 1 4 0v.09a1.7 1.7 0 0 0 1 1.55 1.7 1.7 0 0 0 1.87-.34l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.7 1.7 0 0 0 19.36 9v.01a1.7 1.7 0 0 0 1.55 1H21a2 2 0 1 1 0 4h-.09a1.7 1.7 0 0 0-1.51 1Z"/></svg>',
    refresh: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 11a8 8 0 0 0-14.9-3M4 5v4h4"/><path d="M4 13a8 8 0 0 0 14.9 3M20 19v-4h-4"/></svg>',
    logout: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 17l5-5-5-5M15 12H3"/><path d="M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4"/></svg>',
    search: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="6.5"/><path d="m16 16 4 4"/></svg>',
    shield: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3 5 6v5c0 4.4 2.9 8.5 7 10 4.1-1.5 7-5.6 7-10V6l-7-3Z"/><path d="m9 12 2 2 4-4"/></svg>',
    alert: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 9v4M12 17h.01"/><path d="M10.3 3.9 2.6 17.2A1.8 1.8 0 0 0 4.2 20h15.6a1.8 1.8 0 0 0 1.6-2.8L13.7 3.9a1.8 1.8 0 0 0-3.4 0Z"/></svg>',
    arrow: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h14M13 6l6 6-6 6"/></svg>',
    close: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><path d="m6 6 12 12M18 6 6 18"/></svg>',
    help: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M9.6 9.2a2.5 2.5 0 1 1 3.8 2.2c-.9.6-1.4 1.1-1.4 2.2"/><path d="M12 17h.01"/></svg>',
    wizard: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M18.4 5.6l-2.1 2.1M7.7 16.3l-2.1 2.1"/><circle cx="12" cy="12" r="3.4"/></svg>',
    logs: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 4h14a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1Z"/><path d="M8 9h8M8 13h8M8 17h5"/></svg>',
    sidebar: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M9 4v16"/><path d="m15 9-3 3 3 3"/></svg>',
    sidebarOpen: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M9 4v16"/><path d="m13 9 3 3-3 3"/></svg>',
    sun: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4.2"/><path d="M12 2.5v4M12 17.5v4M2.5 12h4M17.5 12h4M5.3 5.3l2.8 2.8M15.9 15.9l2.8 2.8M18.7 5.3l-2.8 2.8M8.1 15.9l-2.8 2.8"/></svg>',
    moon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/><path d="M18.5 3.5v4M16.5 5.5h4"/></svg>',
    atmosphere: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="3"/><path d="m6 16 4-5 3 3 2-2 3 4"/></svg>',
  };

  function esc(value) {
    return String(value === undefined || value === null ? '' : value)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function text(value) {
    return String(value === undefined || value === null ? '' : value);
  }

  function num(value) {
    const n = Number(value);
    return Number.isFinite(n) ? n : 0;
  }

  function fmtInt(value) {
    return new Intl.NumberFormat('zh-CN').format(num(value));
  }

  function fmtFloat(value, digits = 1) {
    const n = Number(value);
    if (!Number.isFinite(n)) return '—';
    return n.toFixed(digits).replace(/\.0$/, '');
  }

  function fmtDuration(seconds) {
    let total = Math.max(0, Math.floor(num(seconds)));
    const days = Math.floor(total / 86400);
    total -= days * 86400;
    const hours = Math.floor(total / 3600);
    total -= hours * 3600;
    const minutes = Math.floor(total / 60);
    if (days > 0) return `${days}天 ${String(hours).padStart(2, '0')}:${String(minutes).padStart(2, '0')}`;
    if (hours > 0) return `${hours}小时 ${String(minutes).padStart(2, '0')}分`;
    return `${minutes}分 ${String(total % 60).padStart(2, '0')}秒`;
  }

  function fmtTime(value, fallback = '—') {
    if (!value) return fallback;
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return fallback;
    return date.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }

  function fmtDateTime(value, fallback = '—') {
    if (!value) return fallback;
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return fallback;
    return date.toLocaleString('zh-CN', { hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
  }

  function greeting() {
    const hour = new Date().getHours();
    if (hour < 5) return '夜深了';
    if (hour < 11) return '早上好';
    if (hour < 14) return '中午好';
    if (hour < 18) return '下午好';
    return '晚上好';
  }

  function displayValue(value, field) {
    if (value === undefined) return '未设置';
    if (field && field.secret) {
      if (Array.isArray(value)) return value.length ? '已设置（掩码）' : '未设置';
      return value === '' ? '未设置' : '已设置';
    }
    if (Array.isArray(value)) return value.length ? value.join('、') : '空列表';
    if (typeof value === 'boolean') return value ? '开启' : '关闭';
    if (value && typeof value === 'object') {
      try { return JSON.stringify(value); } catch { return '[结构化值]'; }
    }
    if (value === '') return '空字符串';
    return text(value);
  }

  function deepClone(value) {
    if (Array.isArray(value)) return value.map(deepClone);
    if (value && typeof value === 'object') {
      const out = {};
      Object.keys(value).forEach((key) => { out[key] = deepClone(value[key]); });
      return out;
    }
    return value;
  }

  function brandStar(extra = '') {
    return `<span class="brand-star ${extra}" aria-hidden="true"><svg viewBox="0 0 36 36" focusable="false" aria-hidden="true">
      <path d="M18 2L22 14L34 18L22 22L18 34L14 22L2 18L14 14Z" fill="none" stroke="currentColor" stroke-width=".9"/>
      <path d="M18 2L14 14L18 18Z" fill="currentColor" opacity=".82"/>
      <path d="M18 2L22 14L18 18Z" fill="currentColor" opacity=".68"/>
      <path d="M34 18L22 14L18 18Z" fill="currentColor" opacity=".54"/>
      <path d="M34 18L22 22L18 18Z" fill="currentColor" opacity=".42"/>
      <path d="M18 34L22 22L18 18Z" fill="currentColor" opacity=".34"/>
      <path d="M18 34L14 22L18 18Z" fill="currentColor" opacity=".28"/>
      <path d="M2 18L14 22L18 18Z" fill="currentColor" opacity=".54"/>
      <path d="M2 18L14 14L18 18Z" fill="currentColor" opacity=".68"/>
      <path d="M18 9.6L19.8 16.2L26.4 18L19.8 19.8L18 26.4L16.2 19.8L9.6 18L16.2 16.2Z" fill="#EEF2FF" opacity=".72"/>
      <path d="M18 12.8L18.9 17.1L23.2 18L18.9 18.9L18 23.2L17.1 18.9L12.8 18L17.1 17.1Z" fill="#fff"/>
    </svg></span>`;
  }

  async function api(path, options = {}) {
    const method = (options.method || 'GET').toUpperCase();
    const headers = new Headers();
    if (options.body !== undefined) headers.set('Content-Type', 'application/json');
    if (method !== 'GET' && method !== 'HEAD') headers.set('X-Otonashi-Control', '1');
    let response;
    try {
      response = await fetch(path, {
        method,
        headers,
        body: options.body === undefined ? undefined : JSON.stringify(options.body),
        credentials: 'same-origin',
        cache: 'no-store',
        redirect: 'error',
      });
    } catch {
      throw new ApiError('network', '无法连接本机控制面，请确认服务仍在运行。', 0);
    }
    let payload = null;
    const raw = await response.text();
    if (raw) {
      try { payload = JSON.parse(raw); } catch { payload = null; }
    }
    if (!response.ok) {
      const body = payload && payload.error ? payload.error : {};
      if (response.status === 401 && !options.skipAuthRedirect) handleUnauthorized();
      throw new ApiError(
        body.code || `http_${response.status}`,
        body.message || `请求失败（HTTP ${response.status}）`,
        response.status,
        response.headers.get('Retry-After') || '',
      );
    }
    return payload;
  }

  function handleUnauthorized() {
    if (!state.authenticated && ROOT.querySelector('.login-stage')) return;
    state.authenticated = false;
    state.config = null;
    state.help = null;
    stopPolling();
    // 会话失效时日志轮询也必须停：不允许在登录页继续打 /api/logs。
    stopLogsPolling();
    resetLogsState();
    renderLogin('会话已过期，请重新输入控制面 Token。');
  }

  function showToast(message, kind = 'good', timeout = 4200) {
    let stack = ROOT.querySelector('.toast-stack');
    if (!stack) {
      stack = document.createElement('div');
      stack.className = 'toast-stack';
      stack.setAttribute('aria-live', 'polite');
      ROOT.appendChild(stack);
    }
    const toast = document.createElement('div');
    toast.className = `toast toast--${kind}`;
    toast.innerHTML = `<span class="toast__dot" aria-hidden="true"></span><span class="toast__copy">${esc(message)}</span>`;
    stack.appendChild(toast);
    window.setTimeout(() => {
      toast.remove();
      if (stack && !stack.children.length) stack.remove();
    }, timeout);
  }

  function setLoginError(message) {
    const box = ROOT.querySelector('#login-error');
    if (!box) return;
    box.textContent = message || '';
    box.hidden = !message;
  }

  function renderLogin(message = '') {
    document.title = '音无 · 登录';
    document.body.dataset.stage = 'login';
    resetPortraitToLogin();
    ROOT.innerHTML = `
      <div class="login-stage">
        <section class="login-intro" data-audit-card>
          <div class="login-intro__lockup">
            ${brandStar()}
            <div class="login-intro__wordmark">
              <strong>OTONASHI</strong>
              <span>音无 · CONTROL PLANE</span>
            </div>
          </div>
          <p class="login-kicker">LOCAL LOOPBACK / PRIVATE CONSOLE</p>
          <h1>把雾色里的<br><em>音无</em>握在手里。</h1>
          <p>一个只属于本机的控制面。查看运行心跳、账号路由、插件状态，并在玻璃纸上调校四层配置。</p>
          <div class="login-orbit" aria-hidden="true">
            <span class="login-orbit__node login-orbit__node--one"></span>
            <span class="login-orbit__node login-orbit__node--two"></span>
            <span class="login-orbit__node login-orbit__node--three"></span>
            <span class="login-orbit__star">${brandStar()}</span>
          </div>
        </section>
        <section class="login-card" data-audit-card>
          <div class="login-card__head">
            <div>
              <p class="eyebrow">OTONASHI CONTROL</p>
              <h2>回到控制台</h2>
            </div>
            <span class="pill"><span class="pill__dot"></span>LOOPBACK</span>
          </div>
          <p class="login-card__hint">输入 <code>control.token</code>，或在私聊向 Bot 发送「#音无登录」获取一次性链接。只有本机回环会话可以进入。</p>
          <form id="login-form" novalidate>
            <label class="field-label" for="control-token">控制面 Token</label>
            <div class="input-wrap">
              <input class="input" id="control-token" name="token" type="password" autocomplete="current-password" spellcheck="false" placeholder="粘贴控制面访问密钥" aria-describedby="login-note">
              <button class="input-action" type="button" data-action="toggle-token" aria-label="显示或隐藏 Token">显示</button>
            </div>
            <p class="form-note" id="login-note">Token 来自 config.yaml 的 control.token，或环境变量 OTONASHI_CONTROL_TOKEN。</p>
            <div class="form-error" id="login-error" role="alert" ${message ? '' : 'hidden'}>${esc(message)}</div>
            <button class="btn btn--primary btn--block login-submit" id="login-submit" type="submit">
              进入控制台 ${ICONS.arrow}
            </button>
          </form>
          <div class="login-preferences">
            ${themeSwitch('atmosphere-switch--login')}
            ${atmosphereSwitch('atmosphere-switch--login')}
          </div>
          <div class="login-card__foot">
            <span>127.0.0.1 · 会话 HttpOnly</span>
            <span>ADR 0025</span>
          </div>
        </section>
      </div>
      <div class="toast-stack" aria-live="polite"></div>`;

    applyTheme();
    applyAtmosphere();

    const form = ROOT.querySelector('#login-form');
    const input = ROOT.querySelector('#control-token');
    const submit = ROOT.querySelector('#login-submit');
    const toggle = ROOT.querySelector('[data-action="toggle-token"]');
    toggle.addEventListener('click', () => {
      const showing = input.type === 'text';
      input.type = showing ? 'password' : 'text';
      toggle.textContent = showing ? '显示' : '隐藏';
      input.focus();
    });
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      const token = input.value.trim();
      if (!token) {
        setLoginError('请输入控制面 Token。');
        input.focus();
        return;
      }
      setLoginError('');
      submit.disabled = true;
      submit.textContent = '正在验证…';
      try {
        const session = await api(LOGIN_PATH, { method: 'POST', body: { token }, skipAuthRedirect: true });
        state.authenticated = true;
        state.expiresAt = session.expires_at || '';
        await enterApp();
      } catch (error) {
        let msg = error.message || '登录失败。';
        if (error.status === 401) msg = 'Token 不正确，请检查 config.yaml 的 control.token。';
        else if (error.status === 403) msg = '来源校验拒绝：请从本机 http://127.0.0.1 打开控制面。';
        else if (error.status === 429) msg = '尝试次数过多，请 60 秒后再试。';
        else if (error.code === 'network') msg = '无法连接控制面，请确认 Otonashi 仍在运行。';
        setLoginError(msg);
        submit.disabled = false;
        submit.innerHTML = `进入控制台 ${ICONS.arrow}`;
        input.focus();
      }
    });
    window.setTimeout(() => input.focus(), 60);
  }

  function sessionExpiryText() {
    if (!state.expiresAt) return '本机会话';
    return `至 ${fmtTime(state.expiresAt)}`;
  }

export {
  ROOT,
  SESSION_PATH,
  LOGIN_PATH,
  LOGOUT_PATH,
  BACKGROUND_PATH,
  FALLBACK_PORTRAIT_SRC,
  PORTRAIT_EL,
  VIEW_META,
  GROUP_ORDER_NOTE,
  ATMOSPHERE_KEY,
  THEME_KEY,
  THEME_META,
  LOGIN_CODE_ERROR,
  state,
  ApiError,
  ICONS,
  esc,
  text,
  num,
  fmtInt,
  fmtFloat,
  fmtDuration,
  fmtTime,
  fmtDateTime,
  greeting,
  displayValue,
  deepClone,
  brandStar,
  api,
  handleUnauthorized,
  showToast,
  applyTheme,
  setTheme,
  themeMotionReduced,
  themeTransitionOrigin,
  themeSwitch,
  applyAtmosphere,
  setAtmosphere,
  atmosphereSwitch,
  backgroundSwapButton,
  updatePortraitOrientation,
  applyAura,
  detectPortraitAura,
  setBackgroundSwapLoading,
  bindPortraitEvents,
  loadRuntimeBackground,
  resetPortraitToLogin,
  renderLogin,
  setLoginError,
  sessionExpiryText,
  SIDEBAR_KEY,
  readSidebar,
  applySidebar,
  setSidebar,
  toggleSidebar,
};
