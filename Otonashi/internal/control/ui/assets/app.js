import {
  ROOT, SESSION_PATH, LOGIN_PATH, LOGOUT_PATH, LOGIN_CODE_ERROR, VIEW_META, THEME_META,
  ICONS, state, esc, num, api, showToast, sessionExpiryText, brandStar,
  backgroundSwapButton, themeSwitch, atmosphereSwitch, applyTheme, applyAtmosphere,
  setTheme, setAtmosphere, loadRuntimeBackground, bindPortraitEvents, renderLogin,
  applySidebar, toggleSidebar,
} from './app-core.js';
import {
  loadOverview, renderOverview, renderBoardTopbar, handleBoardAction, exitBoardEdit,
  setBoardTitle, commitBoardTitle, boardHasFocus, boardEditing, refreshHost,
} from './app-view-overview.js';
import {
  loadPlugins, renderPluginsView, renderPluginList, flipPluginList, togglePlugin, cssEscape, navPluginCount,
} from './app-view-plugins.js';
import { renderDiagnosticsView } from './app-view-diagnostics.js';
import { loadSystem, renderSystemView, updateSystemGroups } from './app-view-system.js';
import { loadHelp, renderHelpView, reloadHelp } from './app-view-help.js';
import {
  loadLogs, renderLogsView, startLogsPolling, stopLogsPolling, resetLogsState,
  setLogLevel, setLogQuery, setLogFollow, toggleLogPause, reloadLogs,
  clearLogsView, restoreLogsView, copyLogs,
} from './app-view-logs.js';
import {
  loadWizard, renderWizardView, saveWizard, reloadWizard,
} from './app-view-wizard.js';
import {
  openConfig, openSuiteConfig, switchConfigSub, configTogglePlugin, setLayer,
  resetConfigLayer, saveConfig, fieldInherit, fieldSwitch, fieldReveal, addTag, removeTag,
  addGroupSelector, closeConfig,
} from './app-modals.js';

  function updateSetupBanner() {
    const banner = ROOT.querySelector('#setup-banner');
    if (!banner) return;
    const wizard = state.wizard;
    const show = Boolean(wizard && !wizard.error && wizard.needs_setup && state.view !== 'wizard');
    banner.hidden = !show;
  }

  function renderShell() {
    document.title = '音无 · 控制面';
    document.body.dataset.stage = 'app';
    const meta = VIEW_META[state.view] || VIEW_META.overview;
    ROOT.innerHTML = `
      <div class="shell">
        <aside class="sidebar" data-audit-card>
          <div class="sidebar__brand-row">
            <a class="brand" href="/" aria-label="音无控制面首页">
              ${brandStar()}
              <span class="brand__copy">
                <span class="brand__title">OTONASHI</span>
                <span class="brand__sub">音无 · 控制面</span>
              </span>
            </a>
            <button class="icon-btn sidebar__toggle" type="button" data-action="sidebar-toggle" aria-label="收起侧栏" aria-expanded="true" title="收起侧栏">
              <span data-role="sidebar-icon">${ICONS.sidebar}</span>
            </button>
          </div>
          <span class="sidebar__hairline" aria-hidden="true"></span>
          <nav class="nav" aria-label="主导航">
            <span class="nav__label">WORKSPACE</span>
            <button class="nav__item ${state.view === 'overview' ? 'is-active' : ''}" type="button" data-action="view" data-view="overview" title="总览">
              <span class="nav__icon">${ICONS.overview}</span><span class="nav__text">总览</span>
            </button>
            <button class="nav__item ${state.view === 'wizard' ? 'is-active' : ''}" type="button" data-action="view" data-view="wizard" title="首次向导">
              <span class="nav__icon">${ICONS.wizard}</span><span class="nav__text">首次向导</span>
            </button>
            <button class="nav__item ${state.view === 'plugins' ? 'is-active' : ''}" type="button" data-action="view" data-view="plugins" title="插件与配置">
              <span class="nav__icon">${ICONS.plugins}</span><span class="nav__text">插件与配置</span>
              <span class="nav__count" id="nav-plugin-count">${state.plugins ? navPluginCount(state.plugins.plugins) : '—'}</span>
            </button>
            <button class="nav__item ${state.view === 'help' ? 'is-active' : ''}" type="button" data-action="view" data-view="help" title="帮助">
              <span class="nav__icon">${ICONS.help}</span><span class="nav__text">帮助</span>
            </button>
            <button class="nav__item ${state.view === 'system' ? 'is-active' : ''}" type="button" data-action="view" data-view="system" title="系统配置">
              <span class="nav__icon">${ICONS.system}</span><span class="nav__text">系统配置</span>
            </button>
            <button class="nav__item ${state.view === 'logs' ? 'is-active' : ''}" type="button" data-action="view" data-view="logs" title="运行日志">
              <span class="nav__icon">${ICONS.logs}</span><span class="nav__text">运行日志</span>
            </button>
          </nav>
          <div class="sidebar__spacer"></div>
          <div class="sidebar__ambience">
            <div class="sidebar__ambience-head">
              <span class="sidebar__ambience-label">APPEARANCE</span>
              ${backgroundSwapButton()}
            </div>
            ${themeSwitch('atmosphere-switch--sidebar')}
            ${atmosphereSwitch('atmosphere-switch--sidebar')}
          </div>
          <span class="sidebar__hairline" aria-hidden="true"></span>
          <div class="sidebar__compact" role="group" aria-label="外观快捷切换">
            <button class="icon-btn theme-cycle-btn" type="button" data-action="theme-cycle" aria-label="切换界面主题" title="界面主题"><span class="theme-icon theme-icon--sun" aria-hidden="true">${ICONS.sun}</span><span class="theme-icon theme-icon--moon" aria-hidden="true">${ICONS.moon}</span></button>
            <button class="icon-btn" type="button" data-action="atmosphere-cycle" aria-label="切换背景氛围" title="背景氛围">${ICONS.atmosphere}</button>
            <button class="icon-btn" type="button" data-action="background-next" aria-label="换一幅背景" title="换一幅背景">${ICONS.refresh}</button>
          </div>
          <div class="sidebar__foot">
            <div class="session-line"><span>SESSION</span><strong>${esc(sessionExpiryText())}</strong></div>
            <button class="btn btn--ghost logout-btn" type="button" data-action="logout" title="退出登录">
              <span class="nav__icon">${ICONS.logout}</span><span class="nav__text">退出登录</span>
            </button>
          </div>
        </aside>
        <main class="workspace">
          <header class="topbar">
            <div class="topbar__copy">
              <h1 id="view-title">${esc(meta.title)}</h1>
              <p class="topbar__sub" id="view-sub">${esc(meta.sub)}</p>
            </div>
            <div class="topbar__actions">
              <span class="pill pill--good"><span class="pill__dot"></span>本机回环 · 受控写入</span>
              <button class="btn btn--small diag-entry" type="button" data-action="view" data-view="diagnostics">环境体检</button>
              <span class="topbar__board" id="topbar-board"></span>
              <button class="icon-btn" type="button" data-action="refresh" aria-label="刷新当前数据" title="刷新当前数据">${ICONS.refresh}</button>
            </div>
          </header>
          <div class="setup-banner" id="setup-banner" hidden>
            <div class="setup-banner__copy">
              <span class="setup-banner__dot" aria-hidden="true"></span>
              <strong>首次向导尚未完成</strong>
              <span>OneBot 或渲染服务尚未配置完成，保存后需重启音无生效。</span>
            </div>
            <button class="btn btn--small btn--primary" type="button" data-action="view" data-view="wizard">前往首次向导</button>
          </div>
          <section class="view" id="view-root" aria-live="polite"></section>
          <footer class="footer-note">
            <span><strong>OTONASHI</strong> · <span data-theme-footer>${esc(THEME_META[state.theme].footer)}</span></span>
            <span>ADR 0025 · 静态资源经 embed.FS 直出</span>
          </footer>
        </main>
      </div>
      <div class="toast-stack" aria-live="polite"></div>`;
    applyTheme();
    applyAtmosphere();
    applySidebar();
    renderBoardTopbar();
    renderLoading('正在载入本机状态…');
  }

  function renderLoading(label) {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    root.innerHTML = `<div class="panel" data-audit-card><div class="boot boot--compact" role="status">${brandStar('brand-star--boot')}<p class="boot__title">OTONASHI</p><p class="boot__hint">${esc(label)}</p><span class="boot__line" aria-hidden="true"></span></div></div>`;
  }

  function setViewChrome(view) {
    const meta = VIEW_META[view] || VIEW_META.overview;
    const title = ROOT.querySelector('#view-title');
    const sub = ROOT.querySelector('#view-sub');
    if (title) title.textContent = meta.title;
    if (sub) sub.textContent = meta.sub;
    ROOT.querySelectorAll('[data-action="view"]').forEach((button) => {
      button.classList.toggle('is-active', button.dataset.view === view);
    });
    renderBoardTopbar();
  }

  // 切页入场只在这里触发：真实切页与首屏进入。局部刷新（patchOverview /
  // 搜索重绘 / 帮助卡重渲染）不调用，因此不会重播动画。
  function playViewEnter() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    root.classList.remove('is-entering');
    // 读一次布局以便同一节点上重复触发同一动画。
    void root.offsetWidth;
    root.classList.add('is-entering');
    const onEnd = (event) => {
      // 只认根节点自身的动画结束，防止子元素有限时长动画冒泡误触发清理。
      if (event.target !== root) return;
      root.removeEventListener('animationend', onEnd);
      root.classList.remove('is-entering');
    };
    root.addEventListener('animationend', onEnd);
  }

  async function enterApp() {
    state.authenticated = true;
    renderShell();
    try {
      await Promise.all([
        loadOverview({ render: false }),
        loadPlugins({ render: false }),
        loadSystem({ render: false }),
        loadWizard({ render: false }),
      ]);
    } catch (error) {
      if (error.status === 401) return;
      showToast(error.message || '初始化数据失败。', 'bad');
    }
    if (state.wizard && !state.wizard.error && state.wizard.needs_setup) {
      state.view = 'wizard';
    }
    renderView();
    playViewEnter();
    startPolling();
    startHostPolling();
  }

  function startPolling() {
    if (state.polling) return;
    state.polling = window.setInterval(async () => {
      if (!state.authenticated || document.visibilityState !== 'visible' || state.view !== 'overview' || state.config || state.pollBusy) return;
      state.pollBusy = true;
      try {
        await loadOverview({ patch: true });
      } catch (error) {
        if (error.status !== 401) showToast(error.message || '总览刷新失败。', 'warn', 2600);
      } finally {
        state.pollBusy = false;
      }
    }, 10000);
  }

  // 主机资源的独立轻量轮询：只打 /api/host，不带 go-render 探活。
  // 页面隐藏、切走总览、打开设置、看板编辑态或焦点在标题输入框时都不发请求。
  const HOST_POLL_INTERVAL = 4500;
  let hostTimer = 0;

  function startHostPolling() {
    if (hostTimer) return;
    hostTimer = window.setInterval(() => {
      if (!state.authenticated || document.visibilityState !== 'visible') return;
      if (state.view !== 'overview' || state.config) return;
      if (boardEditing() || boardHasFocus()) return;
      refreshHost();
    }, HOST_POLL_INTERVAL);
  }

  function stopHostPolling() {
    if (!hostTimer) return;
    window.clearInterval(hostTimer);
    hostTimer = 0;
  }

  function stopPolling() {
    if (state.polling) {
      window.clearInterval(state.polling);
      state.polling = null;
    }
  }

  function renderView() {
    setViewChrome(state.view);
    if (state.view === 'overview') renderOverview();
    else if (state.view === 'wizard') renderWizardView();
    else if (state.view === 'plugins') renderPluginsView();
    else if (state.view === 'help') renderHelpView();
    else if (state.view === 'logs') renderLogsView();
    else if (state.view === 'diagnostics') renderDiagnosticsView();
    else renderSystemView();
    updateSetupBanner();
    // A view switch starts at the top; keeping the previous scroll position
    // looked like a missing heading when moving from a long plugin list.
    window.scrollTo({ top: 0, left: 0, behavior: 'auto' });
  }

  // navSeq 防竞态 + 120ms 延迟 loading：本机回环通常 2–10ms 返回，直接平滑换入，
  // 全程不闪「正在切换到…」加载卡；只有超过阈值才展示占位。
  let navSeq = 0;
  let navTimer = 0;

  async function switchView(view) {
    if (!VIEW_META[view] || view === state.view) return;
    if (state.config) closeConfig(true);
    const previous = state.view;
    // 离开总览时自动退出未完成的看板编辑态。
    if (previous === 'overview') exitBoardEdit();
    state.view = view;
    // 主机资源轮询只在总览存活：切走立即停止，不留后台请求。
    if (view !== 'overview') stopHostPolling();
    else startHostPolling();
    // 日志轮询只在日志页签存活：切走立即停止，不留后台请求。
    if (previous === 'logs' && view !== 'logs') stopLogsPolling();
    setViewChrome(view);
    const cached = view === 'logs' ? false : Boolean(state[view]);
    if (cached) {
      // Cached views swap synchronously. Rendering a loading placeholder first
      // made every click flash the boot panel even though the data was ready.
      renderView();
      playViewEnter();
      return;
    }
    const seq = ++navSeq;
    window.clearTimeout(navTimer);
    navTimer = window.setTimeout(() => {
      if (seq !== navSeq) return;
      renderLoading('正在切换到' + VIEW_META[view].title + '…');
    }, 120);
    try {
      if (view === 'overview') await loadOverview({ render: false });
      if (view === 'wizard') await loadWizard({ render: false });
      if (view === 'plugins') await loadPlugins({ render: false });
      if (view === 'help') await loadHelp({ render: false });
      if (view === 'system') await loadSystem({ render: false });
      if (view === 'logs') await loadLogs({ render: false });
      if (seq !== navSeq) return;
      window.clearTimeout(navTimer);
      renderView();
      playViewEnter();
      if (view === 'logs') startLogsPolling();
    } catch (error) {
      window.clearTimeout(navTimer);
      if (seq !== navSeq) return;
      if (error.status !== 401) {
        ROOT.querySelector('#view-root').innerHTML = errorPanel(error.message || '载入失败。');
      }
    }
  }

  function errorPanel(message) {
    return `<div class="panel" data-audit-card><div class="empty-state"><strong>没有拿到数据</strong><span>${esc(message)}</span><button class="btn" type="button" data-action="refresh">重新载入</button></div></div>`;
  }

  async function refreshCurrent() {
    const button = ROOT.querySelector('[data-action="refresh"]');
    if (button) button.disabled = true;
    try {
      if (state.view === 'diagnostics') {
        ROOT.querySelector('#diag-run')?.click();
        return;
      }
      if (state.view === 'logs') {
        await reloadLogs();
        showToast('运行日志已刷新。', 'good', 2200);
        return;
      }
      if (state.view === 'help') {
        await reloadHelp();
        return;
      }
      if (state.view === 'wizard') {
        const ok = await loadWizard({ render: false });
        renderView();
        updateSetupBanner();
        if (ok) showToast('首次向导配置已刷新。', 'good', 2200);
        else if (state.wizard && state.wizard.error) showToast(state.wizard.error, 'bad', 4200);
        return;
      }
      await Promise.all([
        loadOverview({ render: false }),
        loadPlugins({ render: false }),
        loadSystem({ render: false }),
      ]);
      renderView();
      showToast('数据已刷新。', 'good', 2200);
    } catch (error) {
      if (error.status !== 401) showToast(error.message || '刷新失败。', 'bad');
    } finally {
      if (button) button.disabled = false;
    }
  }

  async function logout() {
    try {
      await api(LOGOUT_PATH, { method: 'POST' });
    } catch (error) {
      if (error.status !== 401) showToast('退出请求未完成，已清除本地会话视图。', 'warn');
    }
    state.authenticated = false;
    state.overview = null;
    state.plugins = null;
    state.help = null;
    state.system = null;
    state.wizard = null;
    state.systemQuery = '';
    state.config = null;
    stopPolling();
    resetLogsState();
    renderLogin();
  }

  async function bootstrap() {
    const hashParams = new URLSearchParams(window.location.hash.replace(/^#/, ''));
    const params = new URLSearchParams(window.location.search);
    const code = hashParams.get('code') || params.get('code');
    if (code) {
      // Consume the one-time code out of the address bar and history before
      // sending it; it must never linger in a bookmark or screenshot.
      hashParams.delete('code');
      params.delete('code');
      const search = params.toString();
      const hash = hashParams.toString();
      const cleanURL = window.location.pathname + (search ? '?' + search : '') + (hash ? '#' + hash : '');
      window.history.replaceState(null, '', cleanURL);
      try {
        const session = await api(LOGIN_PATH, { method: 'POST', body: { code }, skipAuthRedirect: true });
        state.authenticated = true;
        state.expiresAt = session.expires_at || '';
        await enterApp();
      } catch {
        renderLogin(LOGIN_CODE_ERROR);
      }
      return;
    }
    try {
      const session = await api(SESSION_PATH);
      if (session && session.authenticated) {
        state.authenticated = true;
        state.expiresAt = session.expires_at || '';
        await enterApp();
      } else {
        renderLogin();
      }
    } catch (error) {
      renderLogin(error.code === 'network' ? '无法连接本机控制面，请确认服务仍在运行。' : '控制面初始化失败，请刷新重试。');
    }
  }

  function onRootClick(event) {
    const actionEl = event.target.closest('[data-action]');
    if (!actionEl) {
      // 折叠胶囊态：点击胶囊外壳空白/分隔区域同样顺滑展开。
      if (state.sidebar === 'collapsed' && event.target.closest('.sidebar')) {
        toggleSidebar();
      }
      return;
    }
    const action = actionEl.dataset.action;
    if (action !== 'toggle-token' && action !== 'login') event.preventDefault();
    if (action === 'theme') { setTheme(actionEl.dataset.theme, actionEl); return; }
    if (action === 'atmosphere') { setAtmosphere(actionEl.dataset.mode); return; }
    if (action === 'background-next') { loadRuntimeBackground(true); return; }
    if (action === 'sidebar-toggle') { toggleSidebar(); return; }
    if (action === 'theme-cycle') { setTheme(state.theme === 'midnight' ? 'mist' : 'midnight', actionEl); return; }
    if (action === 'atmosphere-cycle') { setAtmosphere(state.atmosphere === 'clean' ? 'art' : 'clean'); return; }
    if (action === 'view') { switchView(actionEl.dataset.view); return; }
    if (action === 'logout') { logout(); return; }
    if (action === 'refresh') { refreshCurrent(); return; }
    if (action === 'log-level') { setLogLevel(actionEl.dataset.level); return; }
    if (action === 'log-pause') { toggleLogPause(); return; }
    if (action === 'log-refresh') { reloadLogs(); return; }
    if (action === 'log-clear') { clearLogsView(); return; }
    if (action === 'log-restore') { restoreLogsView(); return; }
    if (action === 'log-copy') { copyLogs(); return; }
    if (action === 'help-refresh') { reloadHelp(); return; }
    if (action === 'wizard-save') { saveWizard().then(() => updateSetupBanner()); return; }
    if (action === 'wizard-reload') { reloadWizard().then(() => updateSetupBanner()); return; }
    if (action === 'plugin-filter') {
      state.filters.mode = actionEl.dataset.mode;
      ROOT.querySelectorAll('[data-action="plugin-filter"]').forEach((button) => button.classList.toggle('is-active', button === actionEl));
      flipPluginList(() => renderPluginList());
      return;
    }
    if (action === 'plugin-layout') {
      state.filters.layout = actionEl.dataset.layout === 'flat' ? 'flat' : 'suite';
      flipPluginList(() => renderPluginsView());
      return;
    }
    if (action === 'suite-toggle') {
      const key = actionEl.dataset.suite;
      const expanding = !state.filters.expanded[key];
      state.filters.expanded[key] = expanding;
      flipPluginList(() => renderPluginList());
      if (expanding) {
        const children = ROOT.querySelector(`[data-suite-card="${cssEscape(key)}"] .plugin-suite__children`);
        if (children) children.classList.add('is-just-expanded');
      }
      const next = ROOT.querySelector(`[data-action="suite-toggle"][data-suite="${cssEscape(key)}"]`);
      if (next) next.focus();
      return;
    }
    if (action === 'plugin-toggle') {
      togglePlugin(actionEl.dataset.id, actionEl.dataset.running === 'true');
      return;
    }
    if (action === 'plugin-config') {
      if (actionEl.dataset.suite) openSuiteConfig(actionEl.dataset.suite);
      else openConfig(actionEl.dataset.id);
      return;
    }
    if (action === 'config-close') { closeConfig(); return; }
    if (action === 'config-subtab') { switchConfigSub(actionEl.dataset.id); return; }
    if (action === 'config-toggle') { configTogglePlugin(); return; }
    if (action === 'config-layer') { setLayer(actionEl.dataset.layer); return; }
    if (action === 'config-reset') { resetConfigLayer(); return; }
    if (action === 'config-save') { saveConfig(); return; }
    if (action === 'field-inherit') { fieldInherit(actionEl.dataset.key); return; }
    if (action === 'field-switch') { fieldSwitch(actionEl.dataset.key); return; }
    if (action === 'field-reveal') { fieldReveal(actionEl.dataset.key); return; }
    if (action === 'tag-add') { addTag(actionEl.dataset.key); return; }
    if (action === 'tag-remove') { removeTag(actionEl.dataset.key, num(actionEl.dataset.index)); return; }
    if (action === 'group-add') { addGroupSelector(); return; }
    if (action === 'system-refresh') { refreshCurrent(); return; }
    if (action === 'host-refresh') { refreshHost(); return; }
    if (action.startsWith('board-')) { handleBoardAction(action, actionEl); return; }
  }

  function onRootInput(event) {
    if (event.target && event.target.id === 'plugin-search') {
      state.filters.query = event.target.value;
      flipPluginList(() => renderPluginList());
    }
    if (event.target && event.target.id === 'system-search') {
      state.systemQuery = event.target.value;
      updateSystemGroups();
    }
    if (event.target && event.target.id === 'log-search') {
      setLogQuery(event.target.value);
    }
    if (event.target && event.target.id === 'log-follow') {
      setLogFollow(event.target.checked);
    }
    if (event.target && event.target.dataset && event.target.dataset.boardTitle) {
      setBoardTitle(event.target.dataset.boardTitle, event.target.value);
    }
  }

  // 复选框在部分浏览器只派发 change，这里再兜一层，避免自动跟踪开关与看板标题提交失灵。
  function onRootChange(event) {
    if (event.target && event.target.id === 'log-follow') {
      setLogFollow(event.target.checked);
    }
    if (event.target && event.target.dataset && event.target.dataset.boardTitle) {
      commitBoardTitle(event.target.dataset.boardTitle, event.target.value);
    }
  }

  function onRootKeydown(event) {
    if (event.key === 'Escape' && state.config) {
      closeConfig();
      return;
    }
    if (event.key === 'Enter' && event.target && event.target.id === 'group-new') {
      event.preventDefault();
      addGroupSelector();
    }
  }

  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState !== 'visible') {
      // 页面隐藏即停：日志轮询与主机资源轮询都不允许在后台继续请求。
      stopLogsPolling();
      stopHostPolling();
      return;
    }
    if (!state.authenticated || state.config) return;
    if (state.view === 'logs') {
      startLogsPolling();
      return;
    }
    if (state.view === 'overview') {
      startHostPolling();
      loadOverview({ patch: true }).catch((error) => {
        if (error.status !== 401) showToast(error.message || '恢复可见后刷新失败。', 'warn', 2400);
      });
    }
  });

  document.addEventListener('click', onRootClick);
  document.addEventListener('input', onRootInput);
  document.addEventListener('change', onRootChange);
  document.addEventListener('keydown', onRootKeydown);
  document.addEventListener('submit', (event) => {
    if (event.target && event.target.id === 'setup-form') {
      event.preventDefault();
      saveWizard().then(() => updateSetupBanner());
    }
  });

  function startApp() {
    applyTheme();
    applySidebar();
    bindPortraitEvents();
    bootstrap();
  }

  startApp();

export {
  enterApp,
  stopPolling,
  errorPanel,
};
