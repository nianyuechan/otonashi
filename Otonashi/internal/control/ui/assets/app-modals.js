import { ROOT, state, GROUP_ORDER_NOTE, ICONS, esc, num, api, showToast, deepClone, displayValue } from './app-core.js';
import { loadOverview } from './app-view-overview.js';
import {
  PLUGIN_SUITES, buildPluginGroups, pluginFields, pluginIsShared, pluginDisplayTitle,
  pluginDescription, pluginIsSingleSwitch, suiteForPluginId, cssEscape, pluginErrorText,
  renderPluginsView, loadPlugins, pluginRulesHTML,
} from './app-view-plugins.js';

  // 内置毛玻璃确认框：替代浏览器原生确认对话框（全站不再出现原生弹窗调用）。它挂在 body 上、
  // 位于配置弹窗之上，关闭时只移除自己，绝不销毁底层正在编辑的 #config-overlay；Esc 在捕获阶段拦截，
  // 不会连带触发页面级的「Esc 关闭弹窗」。
  function confirmDialog(options) {
    const settings = options || {};
    const kicker = settings.kicker || '请确认';
    const title = settings.title || '继续操作？';
    const message = settings.message || '';
    const confirmLabel = settings.confirmLabel || '继续';
    const cancelLabel = settings.cancelLabel || '取消';
    return new Promise((resolve) => {
      const previous = document.activeElement;
      const layer = document.createElement('div');
      layer.className = 'confirm-layer';
      layer.setAttribute('role', 'alertdialog');
      layer.setAttribute('aria-modal', 'true');
      layer.setAttribute('aria-labelledby', 'confirm-title');
      layer.setAttribute('aria-describedby', 'confirm-desc');
      layer.innerHTML = `<div class="confirm-card">
        <p class="confirm-card__kicker">${esc(kicker)}</p>
        <h2 id="confirm-title">${esc(title)}</h2>
        <p id="confirm-desc">${esc(message)}</p>
        <div class="confirm-card__actions">
          <button class="btn" type="button" data-confirm="cancel">${esc(cancelLabel)}</button>
          <button class="btn btn--primary" type="button" data-confirm="ok">${esc(confirmLabel)}</button>
        </div>
      </div>`;
      let closing = false;
      let settled = false;
      let result = false;
      let timer = 0;
      const done = () => {
        if (settled) return;
        settled = true;
        window.clearTimeout(timer);
        layer.remove();
        if (previous && typeof previous.focus === 'function') previous.focus();
        resolve(result);
      };
      // 退场：先挂 .is-closing 播放淡出，等 animationend 或兜底定时器再卸载。
      // 收尾幂等：连点、连续 Esc、reduced-motion 缩短动画都不会卡住或残留遮罩。
      const finish = (value) => {
        if (closing) return;
        closing = true;
        result = value;
        document.removeEventListener('keydown', onKey, true);
        layer.classList.add('is-closing');
        const card = layer.querySelector('.confirm-card');
        if (card) card.classList.add('is-closing');
        const onEnd = (event) => {
          // 只认遮罩自身的动画结束，防止子元素动画冒泡误触发提前卸载。
          if (event.target !== layer) return;
          layer.removeEventListener('animationend', onEnd);
          done();
        };
        layer.addEventListener('animationend', onEnd);
        timer = window.setTimeout(done, 220);
      };
      const onKey = (event) => {
        if (event.key === 'Escape') {
          event.preventDefault();
          event.stopPropagation();
          finish(false);
          return;
        }
        if (event.key !== 'Tab') return;
        const focusables = Array.from(layer.querySelectorAll('button'));
        if (!focusables.length) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (event.shiftKey && document.activeElement === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
          event.preventDefault();
          first.focus();
        }
      };
      document.addEventListener('keydown', onKey, true);
      layer.addEventListener('click', (event) => {
        const button = event.target.closest('[data-confirm]');
        if (button) {
          finish(button.dataset.confirm === 'ok');
          return;
        }
        if (event.target === layer) finish(false);
      });
      document.body.appendChild(layer);
      const accept = layer.querySelector('[data-confirm="ok"]');
      if (accept) accept.focus();
    });
  }

  // 配置层级只有两层：global（对所有群与私聊生效）与 groups（按群覆盖）。
  // 旧的 user 覆盖层不再单独呈现，它被合并进 global 的工作副本。
  const LAYER_GLOBAL = 'global';
  const LAYER_GROUPS = 'groups';

  // layerWorkingCopy 是唯一的工作副本来源：
  // global 取 defaults 与 user 的合并（user 覆盖 defaults，与运行时顺序一致），
  // groups 取当前选择器的那一份。
  function layerWorkingCopy(data, layer, selector) {
    const layers = (data && data.layers) || {};
    if (layer === LAYER_GROUPS) {
      return deepClone((layers.groups || {})[selector] || {});
    }
    return { ...(layers.defaults || {}), ...(layers.user || {}) };
  }

  async function loadConfigFor(id, options = {}) {
    const data = await api(`/api/plugins/${encodeURIComponent(id)}/config`);
    const plugin = state.plugins && state.plugins.plugins.find((item) => item.id === id);
    const groups = data.layers && data.layers.groups ? data.layers.groups : {};
    const selectors = Object.keys(groups).sort();
    const selector = selectors.includes('default') ? 'default' : (selectors[0] || 'default');
    state.config = {
      pluginId: id,
      plugin: plugin || null,
      data,
      layer: LAYER_GLOBAL,
      groupSelector: selector,
      working: layerWorkingCopy(data, LAYER_GLOBAL, selector),
      dirty: false,
      busy: false,
      switching: false,
      toggling: false,
      suiteKey: options.suiteKey !== undefined ? options.suiteKey : (suiteForPluginId(id) || ''),
    };
  }

  async function openConfig(id, suiteKey) {
    try {
      await loadConfigFor(id, { suiteKey });
      renderConfigSheet(true);
    } catch (error) {
      if (error.status !== 401) showToast(error.message || '配置载入失败。', 'bad');
    }
  }

  function suiteGroupByKey(key) {
    return buildPluginGroups((state.plugins && state.plugins.plugins) || [])
      .find((group) => group.kind === 'suite' && group.key === key) || null;
  }

  async function openSuiteConfig(key) {
    const group = suiteGroupByKey(key);
    if (!group) return;
    const preferred = group.items.find((plugin) => plugin.has_schema && pluginFields(plugin).length)
      || group.items.find((plugin) => !pluginIsShared(plugin) && plugin.running)
      || group.items[0];
    if (preferred) openConfig(preferred.id, key);
  }

  function configSuiteGroup() {
    const key = state.config && state.config.suiteKey;
    return key ? suiteGroupByKey(key) : null;
  }

  // 锅巴式左竖向子功能栏：列出整个套件的子模块，点击只换右侧内容区。
  // 窄屏由 CSS 收敛成顶部横向滚动条（同一份 DOM，不另渲染一套）。
  function configSidenavHTML() {
    const config = state.config;
    const group = configSuiteGroup();
    if (!config || !group) return '';
    const items = group.items.map((plugin) => {
      const fields = pluginFields(plugin);
      const shared = pluginIsShared(plugin);
      const active = plugin.id === config.pluginId;
      const dotClass = shared ? 'is-shared' : (plugin.running ? 'is-on' : 'is-off');
      const status = shared ? '共享配置' : (plugin.running ? '运行中' : '已停用');
      const count = fields.length ? `${fields.length} 项` : '只读';
      return `<button class="config-sidenav__item ${active ? 'is-active' : ''}" type="button" role="tab" aria-selected="${active}" title="${esc(pluginDisplayTitle(plugin))} · ${status}" data-action="config-subtab" data-id="${esc(plugin.id)}">
        <span class="config-sidenav__dot ${dotClass}"></span>
        <span class="config-sidenav__name">${esc(pluginDisplayTitle(plugin))}</span>
        <span class="config-sidenav__count">${count}</span>
      </button>`;
    }).join('');
    return `<nav class="config-sidenav" aria-label="${esc(group.meta.title)}子功能">
      <p class="config-sidenav__label">${esc(group.meta.title)}</p>
      <div class="config-sidenav__list" role="tablist" aria-label="${esc(group.meta.title)}子功能">${items}</div>
    </nav>`;
  }

  function configLifecycleHTML(plugin) {
    if (!plugin || pluginIsShared(plugin) || plugin.manageable_lifecycle === false) return '';
    return `<button class="btn btn--small btn--temporary config-head__life" type="button" title="仅本次运行生效，重启后自动恢复" data-action="config-toggle">${plugin.running ? '临时停用' : '临时启用'}</button>`;
  }

  async function switchConfigSub(id) {
    const config = state.config;
    if (!config || config.busy || config.switching || id === config.pluginId) return;
    if (config.dirty) {
      const proceed = await confirmDialog({
        kicker: '未保存的修改',
        title: '切换子功能会丢弃修改',
        message: '当前子功能还有未保存的修改，切换后会丢弃。',
        confirmLabel: '丢弃并切换',
      });
      if (!proceed) return;
    }
    config.switching = true;
    try {
      await loadConfigFor(id, { suiteKey: config.suiteKey });
      renderConfigSheet(false, `[data-action="config-subtab"][data-id="${cssEscape(id)}"]`);
    } catch (error) {
      config.switching = false;
      if (error.status !== 401) showToast(error.message || '子功能配置载入失败。', 'bad');
    }
  }

  async function configTogglePlugin() {
    const config = state.config;
    if (!config || config.busy || config.toggling || config.switching) return;
    const plugin = config.plugin;
    if (!plugin || pluginIsShared(plugin) || plugin.manageable_lifecycle === false) return;
    const running = Boolean(plugin.running);
    config.toggling = true;
    const button = ROOT.querySelector('[data-action="config-toggle"]');
    if (button) button.disabled = true;
    try {
      await api(`/api/plugins/${encodeURIComponent(config.pluginId)}/${running ? 'disable' : 'enable'}`, { method: 'POST' });
      showToast(`${pluginDisplayTitle(plugin)} 已${running ? '临时停用' : '临时启用'} · 仅本次运行生效`, 'good');
      await loadPlugins({ render: false });
      await loadOverview({ render: false });
      const latest = state.plugins && state.plugins.plugins.find((item) => item.id === config.pluginId);
      if (latest) config.plugin = latest;
      config.toggling = false;
      if (state.view === 'plugins') renderPluginsView();
      renderConfigSheet(false);
    } catch (error) {
      config.toggling = false;
      if (error.status !== 401) showToast(pluginErrorText(error), 'bad');
      renderConfigSheet(false);
    }
  }

  function configSheetClass() {
    const config = state.config;
    if (!config) return 'config-sheet';
    const fields = pluginFields(config.plugin || {});
    const group = configSuiteGroup();
    // 套件内（多个子模块）一律用宽体分栏；独立单插件保持轻巧尺寸。
    const wide = Boolean(group && group.items.length > 1);
    const compact = !wide && fields.length <= 2;
    return [
      'config-sheet',
      wide ? 'config-sheet--wide' : '',
      compact ? 'config-sheet--compact' : '',
      compact && pluginIsSingleSwitch(config.plugin || {}) ? 'config-sheet--switch' : '',
      config.plugin && pluginIsShared(config.plugin) ? 'config-sheet--shared' : '',
    ].filter(Boolean).join(' ');
  }

  // 顶部紧凑工具条：层级切换 + 群组选择器合并成一行约 42px 高的操作带。
  // 原来那两块常驻的大横幅（.config-context / .layer-note）已整体移除。
  function configToolbarHTML() {
    const config = state.config;
    if (!config) return '';
    const counts = layerCounts();
    const total = pluginFields(config.plugin || {}).length;
    const selectorOptions = groupSelectorOptions();
    const groupBar = config.layer === LAYER_GROUPS ? `<div class="group-bar">
      <label class="field-label field-label--inline" for="group-selector">选择器</label>
      <select class="select" id="group-selector" aria-label="群组选择器">${selectorOptions}</select>
      <div class="group-add">
        <input class="input" id="group-new" placeholder="群号 / 账号:群号" autocomplete="off" aria-label="新增群组选择器">
        <button class="btn btn--small" type="button" data-action="group-add">添加</button>
      </div>
    </div>` : '';
    return `<div class="config-toolbar">
      <div class="layer-tabs" role="tablist" aria-label="配置范围">
        <button class="layer-tab ${config.layer === LAYER_GLOBAL ? 'is-active' : ''}" type="button" role="tab" aria-selected="${config.layer === LAYER_GLOBAL}" data-action="config-layer" data-layer="${LAYER_GLOBAL}" title="全局配置已设 ${counts.global} / ${total} 项；此角标按 schema 字段计，页脚与左侧计数为字段总数">全局配置 <span class="layer-tab__count">已设 ${counts.global} / ${total} 项</span></button>
        <button class="layer-tab ${config.layer === LAYER_GROUPS ? 'is-active' : ''}" type="button" role="tab" aria-selected="${config.layer === LAYER_GROUPS}" data-action="config-layer" data-layer="${LAYER_GROUPS}">分群覆盖 <span class="layer-tab__count">${counts.groups} 群</span></button>
      </div>
      ${groupBar}
      <span class="config-toolbar__hint" title="${esc(state.config.layer === LAYER_GLOBAL ? '全局配置对所有群与私聊生效；未改动项使用默认预设。' : `分群覆盖按 ${GROUP_ORDER_NOTE} 覆盖全局配置。`)}">${esc(toolbarHint())}</span>
    </div>`;
  }

  function toolbarHint() {
    if (state.config.layer === LAYER_GLOBAL) return '对所有群与私聊生效；未改动项使用默认预设';
    // 分群视图的工具条已经有选择器与新增框，提示语保持一行放得下；
    // 完整的覆盖顺序放在 title 属性里。
    return '按选择器逐群覆盖全局配置';
  }

  function configSheetInnerHTML() {
    const config = state.config;
    const data = config.data;
    const plugin = config.plugin || { id: config.pluginId };
    const schema = data.schema || { fields: [] };
    const fields = pluginFields(plugin);
    const description = pluginDescription(plugin) || schema.description || '';
    const shared = pluginIsShared(plugin);
    const status = shared ? '共享配置' : (plugin.running ? '运行中' : '已停用');
    const statusClass = shared ? 'is-shared' : (plugin.running ? 'is-on' : 'is-off');
    const sidenav = configSidenavHTML();
    // 规则区只展示注册规则，不重复能力徽章；共享配置、无规则与插件视图缺失时
    // pluginRulesHTML 返回空串，不留下空「详情」壳子。
    const rulesHTML = pluginRulesHTML(plugin, false, false);
    // 头部只留：中文标题 + 一行副标题 + 状态点 + 可选临时启停 + 关闭钮。
    // 原来那排 5 颗徽章（可保存 / 配置版本 N / N 项设置…）已下沉到页脚小字。
    return `
      <header class="config-head">
        <div class="config-head__copy">
          <h2 id="config-title">${esc(pluginDisplayTitle(plugin))}</h2>
          <p class="config-head__desc">${esc(description || '该条目未提供配置说明。')}</p>
        </div>
        <div class="config-head__side">
          <span class="config-status config-status--${statusClass}"><span class="config-status__dot"></span>${status}</span>
          ${configLifecycleHTML(plugin)}
          <button class="icon-btn" type="button" data-action="config-close" aria-label="关闭配置面板">${ICONS.close}</button>
        </div>
      </header>
      <div class="config-main${sidenav ? ' config-main--split' : ''}">
        ${sidenav}
        <div class="config-content" id="config-content">
          ${configToolbarHTML()}
          ${rulesHTML}
          <div class="field-grid" id="config-fields">${renderConfigFields()}</div>
        </div>
      </div>
      <footer class="config-foot">
        <span class="config-foot__meta" id="config-foot-meta">${configFootMeta()}</span>
        <div class="config-foot__actions">
          <button class="btn btn--ghost" type="button" data-action="config-reset">${esc(resetConfigLabels().button)}</button>
          <button class="btn" type="button" data-action="config-close">取消</button>
          <button class="btn btn--primary" type="button" data-action="config-save" ${(!data.writable || !config.dirty || config.busy) ? 'disabled' : ''}>保存并热更新</button>
        </div>
      </footer>`;
  }

  function renderConfigSheet(initial = false, focusSelector = '') {
    const config = state.config;
    if (!config) return;
    let overlay = ROOT.querySelector('#config-overlay');
    if (initial) {
      // 新挂载：先清掉任何仍在退场的旧节点，避免旧退场动画误删新弹窗。
      ROOT.querySelectorAll('#config-overlay').forEach((node) => node.remove());
      overlay = null;
    }
    if (!overlay) {
      ROOT.insertAdjacentHTML('beforeend', '<div class="overlay" id="config-overlay" role="presentation"><section class="config-sheet" role="dialog" aria-modal="true" aria-labelledby="config-title" data-audit-card></section></div>');
      overlay = ROOT.querySelector('#config-overlay');
      overlay.addEventListener('click', (event) => {
        if (event.target === overlay) closeConfig();
      });
    }
    const sheet = overlay.querySelector('.config-sheet');
    if (!sheet) return;
    sheet.className = configSheetClass();
    // Replace the sheet's contents in place. The overlay element itself stays
    // mounted, so layer/tab/tag changes never replay an entrance animation or
    // drop the dialog's focus owner.
    sheet.innerHTML = configSheetInnerHTML();
    bindConfigControls();
    // 切换子功能 / 切层后右侧内容区回到顶部，顶部与底部操作栏不跟着滚。
    if (!initial) {
      const content = sheet.querySelector('#config-content');
      if (content) content.scrollTop = 0;
    }
    if (initial) {
      window.setTimeout(() => {
        const first = ROOT.querySelector('#config-fields input, #config-fields select, #config-fields button');
        if (first) first.focus();
      }, 60);
    } else if (focusSelector) {
      window.setTimeout(() => {
        const target = ROOT.querySelector(focusSelector);
        if (target) target.focus();
      }, 0);
    }
  }

  // 两个角标都带单位：全局配置统计「schema 字段中已设的项数」，分群覆盖统计「群规则条数」。
  // 全局只数当前 schema 的键，避免历史遗留键把「已设 N / 总数 M」撑到 M 以上。
  function layerCounts() {
    const layers = state.config.data.layers || {};
    const global = { ...(layers.defaults || {}), ...(layers.user || {}) };
    const fields = pluginFields(state.config.plugin || {});
    const globalSet = fields.filter((field) => Object.prototype.hasOwnProperty.call(global, field.key)).length;
    return {
      global: globalSet,
      groups: Object.keys(layers.groups || {}).length,
    };
  }

  function groupSelectorOptions() {
    const groups = (state.config.data.layers && state.config.data.layers.groups) || {};
    const selectors = Object.keys(groups).sort();
    if (!selectors.includes('default')) selectors.unshift('default');
    if (state.config.groupSelector && !selectors.includes(state.config.groupSelector)) selectors.push(state.config.groupSelector);
    return selectors.map((selector) => `<option value="${esc(selector)}" ${selector === state.config.groupSelector ? 'selected' : ''}>${esc(selector)}</option>`).join('');
  }

  function configFootMeta() {
    const config = state.config;
    const dirty = config.dirty ? ' · 有未保存修改' : '';
    const suite = config.suiteKey && PLUGIN_SUITES[config.suiteKey] ? `${PLUGIN_SUITES[config.suiteKey].title} · ` : '';
    // 头部那排徽章下沉到这里：可保存 / 配置版本 / 项数 / 平台。
    const fields = pluginFields(config.plugin || {});
    const writable = config.data.writable ? '可保存' : '只读';
    const platform = config.plugin ? `${config.plugin.id}` : config.pluginId;
    const scope = config.layer === LAYER_GROUPS
      ? `分群覆盖 (${esc(config.groupSelector)})`
      : '全局配置';
    return `${suite}${scope} · ${writable} · 配置版本 ${esc(config.data.revision)} · 共 ${fields.length} 项 · ${esc(platform)} · 改后热生效${dirty}`;
  }

  // effectiveInfo 返回某个字段在当前视图下的生效值与来源。
  // global 层：生效值就是 defaults 与 user 的合并结果（user 覆盖 defaults），
  // 没有配置过才是「默认预设」。
  // groups 层：先看本群是否覆盖，没有则沿选择器链回溯到全局或默认预设。
  function effectiveInfo(field) {
    const data = state.config.data;
    const layers = data.layers || {};
    const defaults = layers.defaults || {};
    const user = layers.user || {};
    const groups = layers.groups || {};
    const fallback = field.default !== undefined ? { value: field.default, label: '默认预设' } : { value: undefined, label: '未设置' };
    const globalMap = { ...defaults, ...user };
    const base = Object.prototype.hasOwnProperty.call(globalMap, field.key)
      ? { value: globalMap[field.key], label: '全局配置' }
      : fallback;
    if (state.config.layer === LAYER_GLOBAL) return base;
    const selector = state.config.groupSelector;
    const chain = groupChain(selector);
    let inherited = base;
    for (const item of chain) {
      if (item === selector) continue;
      if (Object.prototype.hasOwnProperty.call(groups[item] || {}, field.key)) {
        inherited = { value: groups[item][field.key], label: `分群 ${item}` };
      }
    }
    if (Object.prototype.hasOwnProperty.call(groups[selector] || {}, field.key)) {
      return { value: groups[selector][field.key], label: '本层' };
    }
    return inherited;
  }

  // 字段状态文案按视图各安其位：
  // global —— 预设 / 已自定义（↺ 恢复默认）；groups —— 继承中（带真实来源）/ 已覆写（↺ 恢复继承）。
  function fieldStateBadge(field, has, inherited) {
    if (state.config.layer === LAYER_GLOBAL) {
      if (!has) return { text: '预设', tone: '', source: '' };
      return { text: '已自定义', tone: 'is-override', source: '' };
    }
    if (!has) {
      const origin = inherited.label === '全局配置' ? '来自全局配置'
        : (inherited.label === '默认预设' ? '来自默认预设' : `来自${inherited.label}`);
      return { text: '继承中', tone: '', source: origin };
    }
    return { text: '已覆写', tone: 'is-override', source: '' };
  }

  function groupChain(selector) {
    if (!selector || selector === 'default') return ['default'];
    const parts = selector.split(':');
    if (parts.length === 1) return ['default', selector];
    const account = parts[0];
    const group = parts[1];
    if (group === 'default') return ['default', `${account}:default`];
    return ['default', `${account}:default`, group, selector];
  }

  function renderConfigFields() {
    const config = state.config;
    const fields = (config.data.schema && config.data.schema.fields) || [];
    if (!config.data.writable || !fields.length) {
      return `<div class="empty-state field--wide"><strong>没有可编辑的设置</strong><span>该插件没有提供可修改项，或由环境变量控制；不影响正常运行。</span></div>`;
    }
    return fields.map((field) => renderField(field)).join('');
  }

  function fieldKindLabel(kind) {
    const labels = { string: '文本', bool: '开关', int: '整数', float: '小数', enum: '选项', list: '列表', tri: '三态' };
    return labels[kind] || kind;
  }


  function renderField(field) {
    const config = state.config;
    const has = Object.prototype.hasOwnProperty.call(config.working, field.key);
    const inherited = effectiveInfo(field);
    const title = field.title || field.key;
    const wide = field.kind === 'list' ? 'field--wide' : '';
    const badge = fieldStateBadge(field, has, inherited);
    const stateBadge = `<span class="field__badge ${badge.tone}" data-role="field-source" title="${esc(badge.source)}">${esc(badge.text)}</span>`;
    const inheritLabel = state.config.layer === LAYER_GLOBAL ? '恢复默认' : '恢复继承';
    const inheritButton = has
      ? `<button class="field__inherit" type="button" data-action="field-inherit" data-key="${esc(field.key)}" title="撤回本层设置">↺ ${inheritLabel}</button>`
      : '';
    const help = field.description ? `<p class="field__help" title="${esc(field.description)}">${esc(field.description)}</p>` : '';
    return `<article class="field ${wide}" data-field-key="${esc(field.key)}">
      <div class="field__row">
        <div class="field__title"><strong>${esc(title)}</strong><span class="field__key" title="${esc(fieldKindLabel(field.kind))}">${esc(field.key)}</span></div>
        ${help}
        <div class="field__state">${stateBadge}${inheritButton}</div>
        <div class="field__control">${fieldControl(field, has, inherited)}</div>
      </div>
      <p class="field__error" data-role="field-error" hidden></p>
    </article>`;
  }

  // 继承值提示只保留一行，不再与字段描述重复三遍。
  function fieldHint(field, inherited) {
    if (field.secret && field.kind === 'list') return '掩码占位；提交新条目会整体替换该列表。';
    if (field.secret) return '密文只显示掩码；留空或保持 *** 不会覆盖原值。';
    if (field.kind === 'list') return '列表整层替换，不做追加。';
    if (inherited.value === undefined) return '当前没有继承值。';
    return `继承值：${displayValue(inherited.value, field)}`;
  }

  // 全局层没有「继承」对象，只有 schema 预设；分群层才有继承。
  // 所有占位提示共用这个词，避免同一个弹窗里一半写预设、一半写继承。
  function layerBaseLabel() {
    return state.config.layer === LAYER_GLOBAL ? '预设' : '继承';
  }

  // 旧版 YAML 允许把 plugin_covers 写成 map；Schema 现在是 list。读到对象时
  // 按 pluginID=路径 的同一 wire format 展开，编辑和保存都不会丢掉既有映射。
  function listFieldEntries(field, value) {
    if (Array.isArray(value)) {
      return value.filter((item) => typeof item === 'string').map((item) => item.trim()).filter(Boolean);
    }
    if (!value || typeof value !== 'object') return [];
    return Object.keys(value).sort().reduce((items, key) => {
      const text = value[key];
      const pluginID = String(key).trim();
      if (typeof text !== 'string') return items;
      const coverPath = text.trim();
      if (pluginID && coverPath) items.push(`${pluginID}=${coverPath}`);
      return items;
    }, []);
  }

  function fieldControl(field, has, inherited) {
    const value = has ? state.config.working[field.key] : undefined;
    if (field.kind === 'bool') {
      // 锅巴风拨动开关：继承态展示当前生效值并标「继承中」，
      // 点击即写入本层显式覆写；再用 ↺ 继承撤回。
      const effective = has ? Boolean(value) : Boolean(inherited.value);
      return `<div class="switch-wrap">
        <button class="switch ${effective ? 'is-on' : 'is-off'} ${has ? 'is-override' : ''}" type="button" role="switch" aria-checked="${effective}" data-action="field-switch" data-key="${esc(field.key)}" aria-label="${esc(field.title || field.key)}">
          <span class="switch__track"><span class="switch__knob"></span></span>
        </button>
        <span class="switch__state">${effective ? '开' : '关'}</span>
      </div>`;
    }
    if (field.kind === 'enum') {
      const options = [`<option value="" ${has ? '' : 'selected'}>${esc(layerBaseLabel())} · ${esc(displayValue(inherited.value, field))}</option>`]
        .concat((field.enum || []).map((option) => `<option value="${esc(option)}" ${has && String(value) === option ? 'selected' : ''}>${esc(option)}</option>`));
      return `<select class="select" data-config-key="${esc(field.key)}" aria-label="${esc(field.title || field.key)}">${options.join('')}</select>`;
    }
    if (field.kind === 'list') {
      const items = listFieldEntries(field, has ? value : inherited.value);
      const masked = Boolean(field.secret && items.length === 1 && items[0] === '***');
      let tags;
      if (masked) {
        tags = '<span class="tag tag--masked">已设置（掩码）</span>';
      } else if (items.length) {
        tags = items.map((item, index) => `<span class="tag">${esc(item)}<button type="button" data-action="tag-remove" data-key="${esc(field.key)}" data-index="${index}" aria-label="移除 ${esc(item)}">×</button></span>`).join('');
      } else {
        tags = `<span class="tag-empty">${has ? '空列表（覆写）' : `${layerBaseLabel()}列表为空`}</span>`;
      }
      const placeholder = field.secret ? '输入新条目会整体替换当前列表' : '添加一个字符串条目';
      return `<div class="tag-editor" data-tag-key="${esc(field.key)}">
        <div class="tag-row">${tags}</div>
        <div class="tag-add"><input class="input" type="text" data-role="tag-input" data-key="${esc(field.key)}" placeholder="${esc(placeholder)}" autocomplete="off" aria-label="添加 ${esc(field.title || field.key)} 条目"><button class="btn btn--small" type="button" data-action="tag-add" data-key="${esc(field.key)}">添加</button></div>
      </div>`;
    }
    if (field.kind === 'int' || field.kind === 'float') {
      const attributes = [`type="number"`, `step="${field.kind === 'int' ? '1' : 'any'}"`];
      if (field.min !== undefined && field.min !== null) attributes.push(`min="${esc(field.min)}"`);
      if (field.max !== undefined && field.max !== null) attributes.push(`max="${esc(field.max)}"`);
      const raw = has ? value : '';
      return `<input class="input" data-config-key="${esc(field.key)}" ${attributes.join(' ')} value="${esc(raw)}" placeholder="${has ? '' : esc(inherited.value === undefined ? `${layerBaseLabel()}（无值）` : `${layerBaseLabel()} · ${displayValue(inherited.value, field)}`)}" aria-label="${esc(field.title || field.key)}">`;
    }
    const isSecret = Boolean(field.secret);
    let raw = '';
    if (has && !(isSecret && (value === '***' || value === ''))) raw = value;
    const inheritedSecret = inherited.value !== undefined && inherited.value !== null && inherited.value !== '';
    const placeholder = isSecret
      ? (has ? '已设置 · 输入新值覆盖' : (inheritedSecret ? `${layerBaseLabel()} · 已设置，留空保持` : '未设置 · 输入新密文'))
      : (has ? '' : `${layerBaseLabel()} · ${displayValue(inherited.value, field)}`);
    const input = `<input class="input" data-config-key="${esc(field.key)}" type="${isSecret ? 'password' : 'text'}" value="${esc(raw)}" placeholder="${esc(placeholder)}" autocomplete="${isSecret ? 'new-password' : 'off'}" spellcheck="false" aria-label="${esc(field.title || field.key)}">`;
    if (!isSecret) return input;
    // 真密文配一枚 👁 显隐切换，方便临时确认没输错字；旧密文仍以 *** 占位保护。
    return `<div class="secret-wrap">${input}<button class="secret-eye" type="button" data-action="field-reveal" data-key="${esc(field.key)}" title="显示 / 隐藏输入内容" aria-label="显示或隐藏输入内容">👁</button></div>`;
  }

  function bindConfigControls() {
    const form = ROOT.querySelector('#config-fields');
    if (!form) return;
    form.querySelectorAll('[data-config-key]').forEach((control) => {
      control.addEventListener('input', () => {
        const key = control.dataset.configKey;
        if (control.type === 'number') {
          if (control.value === '') delete state.config.working[key];
          else state.config.working[key] = control.value;
        } else {
          state.config.working[key] = control.value;
        }
        markConfigDirty();
        updateFieldMeta(key);
      });
      control.addEventListener('change', () => {
        if (control.tagName === 'SELECT') {
          const key = control.dataset.configKey;
          if (control.value === '') delete state.config.working[key];
          else state.config.working[key] = control.value;
          markConfigDirty();
          updateFieldMeta(key);
        }
      });
    });
    const selector = ROOT.querySelector('#group-selector');
    if (selector) {
      selector.addEventListener('change', async () => {
        if (state.config.dirty) {
          const proceed = await confirmDialog({
            kicker: '未保存的修改',
            title: '切换群组选择器会丢弃修改',
            message: '当前层有未保存修改，切换后会丢弃。',
            confirmLabel: '丢弃并切换',
          });
          if (!proceed) {
            selector.value = state.config.groupSelector;
            return;
          }
        }
        state.config.groupSelector = selector.value;
        state.config.working = layerWorkingCopy(state.config.data, LAYER_GROUPS, selector.value);
        state.config.dirty = false;
        renderConfigSheet(false);
      });
    }
    const addInput = ROOT.querySelector('#group-new');
    if (addInput) {
      // Enter is handled once by the document-level shortcut so a single key
      // press cannot add the same selector twice.
      addInput.addEventListener('keydown', (event) => {
        if (event.key === 'Enter') event.preventDefault();
      });
    }
  }

  function updateFieldMeta(key) {
    const fieldEl = ROOT.querySelector(`[data-field-key="${cssEscape(key)}"]`);
    if (!fieldEl) return;
    const has = Object.prototype.hasOwnProperty.call(state.config.working, key);
    const field = (state.config.data.schema.fields || []).find((item) => item.key === key);
    const inherited = field ? effectiveInfo(field) : { value: undefined, label: '' };
    const source = fieldEl.querySelector('[data-role="field-source"]');
    if (source) {
      const badge = field ? fieldStateBadge(field, has, inherited) : { text: has ? '已自定义' : '预设', tone: has ? 'is-override' : '', source: '' };
      source.textContent = badge.text;
      source.title = badge.source;
      source.classList.toggle('is-override', badge.tone === 'is-override');
    }
    const error = fieldEl.querySelector('[data-role="field-error"]');
    if (error) {
      error.hidden = true;
      error.textContent = '';
    }
    markConfigDirty();
  }

  function markConfigDirty() {
    if (!state.config) return;
    state.config.dirty = true;
    const save = ROOT.querySelector('[data-action="config-save"]');
    if (save) save.disabled = !state.config.data.writable || state.config.busy;
    const meta = ROOT.querySelector('#config-foot-meta');
    if (meta) meta.textContent = configFootMeta();
  }

  async function setLayer(layer) {
    if (!state.config || state.config.layer === layer) return;
    if (state.config.dirty) {
      const proceed = await confirmDialog({
        kicker: '未保存的修改',
        title: '切换配置范围会丢弃修改',
        message: '当前范围有未保存修改，切换后会丢弃。',
        confirmLabel: '丢弃并切换',
      });
      if (!proceed) return;
    }
    state.config.layer = layer;
    state.config.dirty = false;
    if (layer === LAYER_GROUPS) {
      const groups = Object.keys(state.config.data.layers.groups || {}).sort();
      if (!groups.includes(state.config.groupSelector)) state.config.groupSelector = groups.includes('default') ? 'default' : (groups[0] || 'default');
    }
    state.config.working = layerWorkingCopy(state.config.data, layer, state.config.groupSelector);
    renderConfigSheet(false);
  }

  async function addGroupSelector() {
    const input = ROOT.querySelector('#group-new');
    if (!input || !state.config) return;
    const selector = input.value.trim();
    if (!validSelector(selector)) {
      showToast('选择器必须是 default、正整数群号、账号:default 或 账号:群号。', 'bad');
      input.focus();
      return;
    }
    if (state.config.dirty) {
      const proceed = await confirmDialog({
        kicker: '未保存的修改',
        title: '切换群组选择器会丢弃修改',
        message: '当前层有未保存修改，切换后会丢弃。',
        confirmLabel: '丢弃并切换',
      });
      if (!proceed) return;
    }
    state.config.groupSelector = selector;
    state.config.working = layerWorkingCopy(state.config.data, LAYER_GROUPS, selector);
    state.config.dirty = false;
    renderConfigSheet(false);
  }

  function validSelector(selector) {
    if (selector === 'default') return true;
    const parts = selector.split(':');
    if (parts.length > 2) return false;
    const positive = (value) => /^[1-9]\d*$/.test(value);
    if (parts.length === 1) return positive(parts[0]);
    return positive(parts[0]) && (parts[1] === 'default' || positive(parts[1]));
  }

  // 拨动开关：继承态展示当前生效值，点击即写入本层显式覆写（开 / 关）。
  function fieldSwitch(key) {
    if (!state.config) return;
    const field = (state.config.data.schema.fields || []).find((item) => item.key === key);
    if (!field || field.kind !== 'bool') return;
    const has = Object.prototype.hasOwnProperty.call(state.config.working, key);
    const current = has ? Boolean(state.config.working[key]) : Boolean(effectiveInfo(field).value);
    state.config.working[key] = !current;
    renderConfigFieldsInto();
  }

  // 真密文的显隐预览：只在输入框上切 text / password，不读回后端明文。
  function fieldReveal(key) {
    const input = ROOT.querySelector(`[data-config-key="${cssEscape(key)}"]`);
    if (!input) return;
    const revealed = input.type === 'text';
    input.type = revealed ? 'password' : 'text';
    const button = ROOT.querySelector(`[data-action="field-reveal"][data-key="${cssEscape(key)}"]`);
    if (button) button.classList.toggle('is-on', !revealed);
  }

  function renderConfigFieldsInto() {
    const container = ROOT.querySelector('#config-fields');
    if (!container || !state.config) return;
    container.innerHTML = renderConfigFields();
    bindConfigControls();
    markConfigDirty();
  }

  function fieldInherit(key) {
    if (!state.config) return;
    delete state.config.working[key];
    renderConfigFieldsInto();
  }

  // 分群覆盖下查看一个尚未单独覆写的列表字段时，界面显示的是继承来的条目。
  // 增删前必须先把继承的生效数组浅拷贝进工作副本，否则「添加」会把继承列表整体
  // 覆盖丢光、「×」点继承条目也毫无反应。
  function tagWorkingList(key) {
    const config = state.config;
    const field = (config.data.schema.fields || []).find((item) => item.key === key);
    const has = Object.prototype.hasOwnProperty.call(config.working, key);
    if (has) {
      const raw = field ? listFieldEntries(field, config.working[key]) : [];
      return (raw.length === 1 && raw[0] === '***') ? [] : raw;
    }
    if (!field || field.secret) return [];
    return listFieldEntries(field, effectiveInfo(field).value);
  }

  function addTag(key) {
    const editor = ROOT.querySelector(`[data-tag-key="${cssEscape(key)}"]`);
    if (!editor || !state.config) return;
    const input = editor.querySelector('[data-role="tag-input"]');
    const value = input ? input.value.trim() : '';
    if (!value) {
      if (input) input.focus();
      return;
    }
    const existing = tagWorkingList(key);
    if (!existing.includes(value)) existing.push(value);
    state.config.working[key] = existing;
    input.value = '';
    renderConfigFieldsInto();
    const next = ROOT.querySelector(`[data-tag-key="${cssEscape(key)}"] [data-role="tag-input"]`);
    if (next) next.focus();
  }

  function removeTag(key, index) {
    if (!state.config) return;
    const current = tagWorkingList(key);
    if (index < 0 || index >= current.length) return;
    current.splice(index, 1);
    state.config.working[key] = current;
    renderConfigFieldsInto();
  }

  function validateConfig() {
    const config = state.config;
    const schema = config.data.schema || { fields: [] };
    const index = {};
    schema.fields.forEach((field) => { index[field.key] = field; });
    const errors = {};
    Object.keys(config.working).forEach((key) => {
      const field = index[key];
      if (!field) return;
      const value = config.working[key];
      if (field.kind === 'string' || field.kind === 'enum') {
        if (typeof value !== 'string') {
          errors[key] = '需要一个字符串。';
          return;
        }
        if (field.kind === 'enum' && !(field.enum || []).includes(value)) {
          errors[key] = `必须是 ${field.enum.join(' / ')} 之一。`;
        }
        if (!field.secret && field.kind === 'string') {
          // Empty strings are valid overrides; no extra validation.
        }
        return;
      }
      if (field.kind === 'bool') {
        if (typeof value !== 'boolean') errors[key] = '需要一个布尔值。';
        return;
      }
      if (field.kind === 'int' || field.kind === 'float') {
        const n = Number(value);
        if (!Number.isFinite(n)) {
          errors[key] = '需要一个数字。';
          return;
        }
        if (field.kind === 'int' && !Number.isInteger(n)) {
          errors[key] = '需要一个整数。';
          return;
        }
        if (field.min !== undefined && field.min !== null && n < Number(field.min)) errors[key] = `不能小于 ${field.min}。`;
        if (field.max !== undefined && field.max !== null && n > Number(field.max)) errors[key] = `不能大于 ${field.max}。`;
        return;
      }
      if (field.kind === 'list') {
        if (!Array.isArray(value) && (!value || typeof value !== 'object')) {
          errors[key] = '需要一个字符串列表。';
          return;
        }
        if (Array.isArray(value) && value.some((item) => typeof item !== 'string')) {
          errors[key] = '需要一个字符串列表。';
        }
      }
    });
    return errors;
  }

  function normalizeLayer() {
    const fieldIndex = {};
    (state.config.data.schema.fields || []).forEach((field) => { fieldIndex[field.key] = field; });
    const output = {};
    Object.keys(state.config.working).forEach((key) => {
      const field = fieldIndex[key];
      if (!field) return;
      const value = state.config.working[key];
      if (field.kind === 'int' || field.kind === 'float') output[key] = Number(value);
      else if (field.kind === 'list') output[key] = listFieldEntries(field, value);
      else output[key] = value;
    });
    return output;
  }

  async function saveConfig() {
    const config = state.config;
    if (!config || config.busy) return;
    const errors = validateConfig();
    const keys = Object.keys(errors);
    ROOT.querySelectorAll('[data-role="field-error"]').forEach((el) => { el.hidden = true; el.textContent = ''; });
    if (keys.length) {
      keys.forEach((key) => {
        const box = ROOT.querySelector(`[data-field-key="${cssEscape(key)}"] [data-role="field-error"]`);
        if (box) { box.textContent = errors[key]; box.hidden = false; }
      });
      showToast(`还有 ${keys.length} 个字段需要修正。`, 'bad');
      const first = ROOT.querySelector(`[data-field-key="${cssEscape(keys[0])}"] input, [data-field-key="${cssEscape(keys[0])}"] select`);
      if (first) first.focus();
      return;
    }
    const cleaned = normalizeLayer();
    let payload;
    if (config.layer === LAYER_GROUPS) {
      // 分群覆盖只提交当前 selector 的增量补丁与期望版本，绝不整表回传所有群，
      // 避免覆盖其他管理员刚保存的群规则。
      payload = {
        group_patches: { [config.groupSelector]: cleaned },
        expected_revision: config.data.revision,
      };
    } else {
      // 全局配置保存时带上 promote_user_to_defaults：服务端把遗留的旧 user 覆盖层
      // 安全地提升进 defaults，并清掉 user 里已声明于 Schema 的键（含密文）。
      // 密文不会被这次整表保存抹掉——服务端从基线继承。
      payload = { defaults: cleaned, promote_user_to_defaults: true, expected_revision: config.data.revision };
    }
    config.busy = true;
    const save = ROOT.querySelector('[data-action="config-save"]');
    if (save) { save.disabled = true; save.textContent = '正在写回…'; }
    const releaseSave = () => {
      config.busy = false;
      const button = ROOT.querySelector('[data-action="config-save"]');
      if (button) { button.disabled = false; button.textContent = '保存并热更新'; }
    };
    try {
      const result = await api(`/api/plugins/${encodeURIComponent(config.pluginId)}/config`, { method: 'PUT', body: payload });
      state.revision = num(result.revision);
      showToast(`${pluginDisplayTitle(config.plugin || { id: config.pluginId })} 已保存并生效 · 配置版本 ${result.revision}`, 'good');
      await loadPlugins();
      await reloadConfig();
    } catch (error) {
      if (error.status === 401) {
        releaseSave();
        return;
      }
      if (error.code === 'revision_conflict') {
        releaseSave();
        const reload = await confirmDialog({
          kicker: '配置版本冲突',
          title: '配置已在其他页面更新',
          message: `当前页面基于配置版本 ${config.data.revision}，服务端已有更新版本。加载最新版本会获取服务端当前配置内容并替换当前表单；保留草稿可停留在当前弹窗继续对照，已填内容不会被清空。`,
          confirmLabel: '加载最新版本',
          cancelLabel: '保留草稿',
        });
        if (reload) {
          try {
            await loadPlugins();
            await reloadConfig();
            showToast('已加载最新配置，请确认后重新保存。', 'good');
          } catch (reloadError) {
            if (reloadError.status !== 401) showToast(reloadError.message || '最新配置载入失败。', 'bad');
          }
        } else {
          showToast('已保留当前草稿；请对照最新版本后再保存。', 'warn');
        }
        return;
      }
      showToast(saveErrorText(error), 'bad', 6500);
      releaseSave();
    }
  }

  async function reloadConfig() {
    const config = state.config;
    if (!config) return;
    const data = await api(`/api/plugins/${encodeURIComponent(config.pluginId)}/config`);
    const plugin = state.plugins && state.plugins.plugins.find((item) => item.id === config.pluginId);
    const groups = data.layers && data.layers.groups ? data.layers.groups : {};
    let selector = config.groupSelector;
    if (config.layer === 'groups' && !Object.prototype.hasOwnProperty.call(groups, selector)) {
      selector = Object.keys(groups).sort().includes('default') ? 'default' : (Object.keys(groups).sort()[0] || 'default');
    }
    state.config = {
      pluginId: config.pluginId,
      plugin: plugin || config.plugin,
      data,
      layer: config.layer,
      groupSelector: selector,
      working: layerWorkingCopy(data, config.layer, selector),
      dirty: false,
      busy: false,
      switching: false,
      toggling: false,
      suiteKey: config.suiteKey || '',
    };
    renderConfigSheet(false);
  }

  function saveErrorText(error) {
    if (error.status === 403) return '保存被来源/CSRF 校验拒绝，请从本机控制台重试。';
    if (error.code === 'revision_conflict') return '配置已在其他页面更新，请加载最新版本后重试。';
    if (error.code === 'no_config_file') return '当前启动没有显式配置文件路径，控制面拒绝写入。';
    if (error.code === 'schema_unavailable') return '该插件没有可编辑设置。';
    if (error.code === 'invalid_settings') return `参数校验失败：${error.message}`;
    if (error.code === 'save_failed') return '写回失败，原配置文件已保留。请查看 Otonashi 日志。';
    return error.message || '保存失败。';
  }

  async function closeConfig(force = false) {
    const config = state.config;
    if (!config) return;
    if (!force && config.dirty) {
      const proceed = await confirmDialog({
        kicker: '未保存的修改',
        title: '关闭会丢弃修改',
        message: '还有未保存的修改，确定关闭吗？',
        confirmLabel: '丢弃并关闭',
      });
      if (!proceed) return;
    }
    // 先清状态：退场期间不允许再次触发关闭，也不让新弹窗复用旧 state.config。
    state.config = null;
    const overlay = ROOT.querySelector('#config-overlay');
    if (!overlay || overlay.dataset.closing === '1') return;
    overlay.dataset.closing = '1';
    overlay.classList.add('is-closing');
    const sheet = overlay.querySelector('.config-sheet');
    if (sheet) sheet.classList.add('is-closing');
    // 幂等收尾：animationend 与兜底定时器谁先到谁执行，只移除自己这一张节点。
    let settled = false;
    let timer = 0;
    const done = () => {
      if (settled) return;
      settled = true;
      window.clearTimeout(timer);
      overlay.remove();
    };
    const onEnd = (event) => {
      // 只认遮罩自身的动画结束，防止子弹窗动画冒泡误触发提前卸载。
      if (event.target !== overlay) return;
      overlay.removeEventListener('animationend', onEnd);
      done();
    };
    overlay.addEventListener('animationend', onEnd);
    timer = window.setTimeout(done, 220);
  }

  // 底栏清空按钮的文案随当前视图动态切换。
  function resetConfigLabels() {
    if (state.config && state.config.layer === LAYER_GROUPS) {
      return { button: '清空当前规则', title: '清空该分群的非密钥覆盖？', confirm: '清空规则', toast: '已清空该分群的覆盖草稿；保存后才会写回 YAML。' };
    }
    return { button: '恢复默认', title: '清空当前全局非密钥自定义？', confirm: '恢复默认', toast: '已清空全局自定义草稿；保存后才会写回 YAML。' };
  }

  async function resetConfigLayer() {
    const config = state.config;
    if (!config) return;
    const labels = resetConfigLabels();
    const proceed = await confirmDialog({
      kicker: '清空草稿',
      title: labels.title,
      message: '密钥字段会由服务端保留原值；保存后才会写回 YAML。',
      confirmLabel: labels.confirm,
    });
    if (!proceed) return;
    config.working = {};
    config.dirty = true;
    renderConfigFieldsInto();
    showToast(labels.toast, 'warn');
  }

export {
  confirmDialog,
  loadConfigFor,
  openConfig,
  suiteGroupByKey,
  openSuiteConfig,
  configSuiteGroup,
  configSidenavHTML,
  configLifecycleHTML,
  switchConfigSub,
  configTogglePlugin,
  configSheetClass,
  configToolbarHTML,
  toolbarHint,
  configSheetInnerHTML,
  renderConfigSheet,
  layerCounts,
  layerWorkingCopy,
  resetConfigLabels,
  groupSelectorOptions,
  configFootMeta,
  effectiveInfo,
  fieldStateBadge,
  groupChain,
  renderConfigFields,
  fieldKindLabel,
  renderField,
  fieldHint,
  fieldControl,
  bindConfigControls,
  updateFieldMeta,
  markConfigDirty,
  setLayer,
  addGroupSelector,
  validSelector,
  fieldSwitch,
  fieldReveal,
  renderConfigFieldsInto,
  fieldInherit,
  addTag,
  removeTag,
  validateConfig,
  normalizeLayer,
  saveConfig,
  reloadConfig,
  saveErrorText,
  closeConfig,
  resetConfigLayer,
};
