import { ROOT, state, ICONS, esc, text, num, fmtInt, api, showToast } from './app-core.js';
import { errorPanel } from './app.js';
import { loadOverview } from './app-view-overview.js';

  async function loadPlugins(options = {}) {
    const data = await api('/api/plugins');
    state.plugins = data;
    state.revision = num(data.settings_revision);
    const count = ROOT.querySelector('#nav-plugin-count');
    if (count) count.textContent = String(navPluginCount(data.plugins));
    if (options.render !== false && state.view === 'plugins' && !state.config) renderPluginsView();
  }

  const PLUGIN_SHARED_IDS = Object.freeze([
    'logier.illustration',
  ]);

  const PLUGIN_TITLES = Object.freeze({
    'builtin.system': '系统指令',
    'deer.core': '鹿管',
    'logier.cpmaker': '今日 CP',
    'logier.customapi': '自定义指令',
    'logier.emojihub': '表情包仓库',
    'logier.exit': '退群通知',
    'logier.hello': '问候回复',
    'logier.help': '帮助菜单',
    'logier.illustration': '共享图库',
    'logier.jrys': '今日运势',
    'logier.marry': '今日老婆',
    'logier.poke': '戳一戳回应',
    'logier.sign': '每日签到',
    'logier.suangua': '算卦',
    'logier.tarot': '塔罗占卜',
    'logier.welcome': '入群欢迎',
    'memes.core': '表情合成',
    'miao.profile': '角色面板',
    'rconsole': '平台解析',
    'stats': '触发统计',
    'webpage': '网页解析',
    'webpage.auto': '自动网页解析',
    'webpage.github': 'GitHub 预览',
  });

  const PLUGIN_DESCRIPTIONS = Object.freeze({
    'logier.illustration': '本地图库、远程图源与头像模板。',
    'miao.profile': '原神、星铁角色面板与伤害展示。',
  });

  const PLUGIN_SUITES = Object.freeze({
    logier: Object.freeze({
      key: 'logier',
      title: '洛琪插件',
      marker: 'logier.*',
      description: '签到、运势、互动与群管玩法合集。',
      order: Object.freeze([
        'logier.illustration',
        'logier.sign',
        'logier.jrys',
        'logier.marry',
        'logier.cpmaker',
        'logier.tarot',
        'logier.suangua',
        'logier.poke',
        'logier.emojihub',
        'logier.customapi',
        'logier.welcome',
        'logier.exit',
        'logier.hello',
        'logier.help',
      ]),
    }),
    webpage: Object.freeze({
      key: 'webpage',
      title: '网页解析',
      marker: 'webpage*',
      description: '网页截图、自动解析与 GitHub 预览。',
      order: Object.freeze(['webpage', 'webpage.auto', 'webpage.github']),
    }),
  });

  const PLUGIN_GROUP_ORDER = Object.freeze([
    'logier',
    'webpage',
    'rconsole',
    'memes.core',
    'miao.profile',
    'deer.core',
    'stats',
    'builtin.system',
  ]);

  function renderPluginsView() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    if (!state.plugins) {
      root.dataset.renderedView = '';
      root.innerHTML = errorPanel('插件目录尚未载入。');
      return;
    }
    root.dataset.renderedView = 'plugins';
    const mode = state.filters.mode || 'all';
    const layout = state.filters.layout === 'flat' ? 'flat' : 'suite';
    const modeButton = (value, label) => `<button class="segmented__btn ${mode === value ? 'is-active' : ''}" type="button" data-action="plugin-filter" data-mode="${value}">${label}</button>`;
    const layoutButton = (value, label) => `<button class="plugin-layout__btn ${layout === value ? 'is-active' : ''}" type="button" data-action="plugin-layout" data-layout="${value}" aria-pressed="${layout === value}">${label}</button>`;
    root.innerHTML = `
      <section class="panel plugin-directory" data-audit-card>
        <div class="toolbar plugin-directory__toolbar">
          <label class="search-box">
            <span class="sr-only">搜索插件或子功能</span>
            ${ICONS.search}
            <input class="input" id="plugin-search" type="search" placeholder="搜索插件、子功能或 ID…" autocomplete="off">
          </label>
          <div class="segmented" role="group" aria-label="插件筛选">
            ${modeButton('all', '全部')}
            ${modeButton('configurable', '可配置')}
            ${modeButton('running', '运行中')}
            ${modeButton('stopped', '已停用')}
          </div>
          <div class="plugin-layout" role="group" aria-label="插件视图">
            ${layoutButton('suite', '按套件')}
            ${layoutButton('flat', '全部平铺')}
          </div>
          <button class="btn btn--small" type="button" data-action="refresh">刷新</button>
        </div>
        <div class="plugin-summary">
          <span id="plugin-summary-text"></span>
          <span class="plugin-summary__visible" id="plugin-summary-visible"></span>
        </div>
      </section>
      <div class="plugin-list" id="plugin-list"></div>`;
    const search = ROOT.querySelector('#plugin-search');
    if (search) search.value = state.filters.query;
    renderPluginList();
  }

  function pluginFields(plugin) {
    return plugin && plugin.schema && Array.isArray(plugin.schema.fields) ? plugin.schema.fields : [];
  }

  function pluginIsShared(plugin) {
    return Boolean(plugin && plugin.kind === 'shared');
  }

  function navPluginCount(plugins) {
    return Array.isArray(plugins) ? plugins.filter((plugin) => !pluginIsShared(plugin)).length : 0;
  }

  function pluginDisplayTitle(plugin) {
    if (!plugin) return '';
    const mapped = PLUGIN_TITLES[plugin.id];
    if (mapped) return mapped;
    const description = text(plugin.description).trim();
    if (description) {
      const first = description.split(/[：:，,。；;（(]/)[0].trim();
      if (first) return first.length > 16 ? `${first.slice(0, 15)}…` : first;
    }
    return plugin.id || '未命名插件';
  }

  function pluginDescription(plugin) {
    if (!plugin) return '未提供描述';
    return PLUGIN_DESCRIPTIONS[plugin.id] || plugin.description || '未提供描述';
  }

  function pluginIsSingleSwitch(plugin) {
    const fields = pluginFields(plugin);
    return fields.length === 1 && fields[0].key === 'enabled' && fields[0].kind === 'bool';
  }

  function pluginActionLabel(plugin) {
    const count = pluginFields(plugin).length;
    if (!count) return '暂无配置';
    return count > 1 ? `配置 (${count} 项)` : '配置';
  }

  function suiteForPluginId(id) {
    if (!id) return '';
    if (id === 'logier' || id.startsWith('logier.')) return 'logier';
    if (id === 'webpage' || id.startsWith('webpage.')) return 'webpage';
    return '';
  }

  function pluginTitleMatches(plugin) {
    const query = state.filters.query.trim().toLowerCase();
    if (!query) return false;
    return [pluginDisplayTitle(plugin), plugin.id].join(' ').toLowerCase().includes(query);
  }

  function pluginQueryMatches(plugin) {
    const query = state.filters.query.trim().toLowerCase();
    if (!query) return true;
    const haystack = [
      pluginDisplayTitle(plugin),
      plugin.id,
      plugin.description,
      ...(plugin.capabilities || []),
      ...((plugin.rules || []).map((rule) => `${rule.description || ''} ${rule.id || ''}`)),
    ].join(' ').toLowerCase();
    return haystack.includes(query);
  }

  function pluginMatchesMode(plugin) {
    const mode = state.filters.mode;
    const fields = pluginFields(plugin);
    const shared = pluginIsShared(plugin);
    if (mode === 'running' && (!plugin.running || shared)) return false;
    if (mode === 'stopped' && (plugin.running || shared)) return false;
    if (mode === 'configurable' && !fields.length) return false;
    return true;
  }

  function pluginMatches(plugin) {
    return pluginQueryMatches(plugin) && pluginMatchesMode(plugin);
  }

  function suiteMetaMatches(meta) {
    const query = state.filters.query.trim().toLowerCase();
    if (!query) return false;
    return [meta.title, meta.marker].join(' ').toLowerCase().includes(query);
  }

  function buildPluginGroups(plugins) {
    const source = Array.isArray(plugins) ? plugins.slice() : [];
    const groups = [];
    const assigned = new Set();
    for (const key of ['logier', 'webpage']) {
      const meta = PLUGIN_SUITES[key];
      const order = meta.order;
      const items = source
        .filter((plugin) => !assigned.has(plugin.id) && suiteForPluginId(plugin.id) === key)
        .sort((a, b) => {
          const ai = order.indexOf(a.id);
          const bi = order.indexOf(b.id);
          return (ai < 0 ? Number.MAX_SAFE_INTEGER : ai) - (bi < 0 ? Number.MAX_SAFE_INTEGER : bi)
            || (a.id || '').localeCompare(b.id || '');
        });
      items.forEach((plugin) => assigned.add(plugin.id));
      if (items.length) groups.push({ kind: 'suite', key, meta, items });
    }
    const standalone = source
      .filter((plugin) => !assigned.has(plugin.id))
      .sort((a, b) => {
        const ai = PLUGIN_GROUP_ORDER.indexOf(a.id);
        const bi = PLUGIN_GROUP_ORDER.indexOf(b.id);
        return (ai < 0 ? Number.MAX_SAFE_INTEGER : ai) - (bi < 0 ? Number.MAX_SAFE_INTEGER : bi)
          || (a.id || '').localeCompare(b.id || '');
      });
    standalone.forEach((plugin) => groups.push({ kind: 'plugin', key: `plugin:${plugin.id}`, plugin }));
    return groups;
  }

  function pluginMatchesSummary(plugins) {
    const runnable = plugins.filter((plugin) => !pluginIsShared(plugin));
    return {
      pluginTotal: runnable.length,
      sharedTotal: plugins.filter(pluginIsShared).length,
      runningTotal: runnable.filter((plugin) => plugin.running).length,
    };
  }

  function suiteState(meta) {
    const items = meta.items;
    const runnable = items.filter((plugin) => !pluginIsShared(plugin));
    const running = runnable.filter((plugin) => plugin.running).length;
    const hasShared = items.some(pluginIsShared);
    const allRunning = runnable.length > 0 && running === runnable.length;
    const noneRunning = running === 0;
    const statusClass = noneRunning ? 'plugin-status--off' : (allRunning ? 'plugin-status--on' : 'plugin-status--mixed');
    const note = hasShared && allRunning ? '含共享图库' : (allRunning ? '' : '部分停用');
    return { runnable, running, hasShared, statusClass, note, statusText: `${running}/${runnable.length} 运行中` };
  }

  function pluginStatusHTML(plugin, mini = false) {
    const shared = pluginIsShared(plugin);
    const size = mini ? ' plugin-status--mini' : '';
    if (shared) return `<span class="plugin-status plugin-status--shared${size}"><span class="plugin-status__dot"></span>共享配置</span>`;
    return `<span class="plugin-status ${plugin.running ? 'plugin-status--on' : 'plugin-status--off'}${size}"><span class="plugin-status__dot"></span>${plugin.running ? '运行中' : '已停用'}</span>`;
  }

  function pluginRulesHTML(plugin, compact = false, includeTech = true) {
    if (pluginIsShared(plugin)) return '';
    const capabilities = Array.isArray(plugin.capabilities) ? plugin.capabilities : [];
    const rules = Array.isArray(plugin.rules) ? plugin.rules : [];
    const tech = includeTech ? pluginTechHTML(plugin, capabilities) : '';
    if (!rules.length && !tech) return '';
    return `<details class="rules ${compact ? 'rules--compact' : ''}"><summary>${rules.length ? `规则 ${rules.length} 条` : '详情'}</summary>${rules.length ? `<div class="rule-list">${rules.map((rule) => `<div class="rule-row">
      <span class="rule-row__desc">${esc(rule.description || rule.id)}</span>
      <span class="rule-row__event">${esc(pluginEventLabel(rule.event))}</span>
      ${rule.pattern ? `<code class="rule-row__pattern">${esc(rule.pattern)}</code>` : ''}
      <span class="rule-row__meta">${esc(rule.id)}${rule.permission ? ` · ${esc(permissionLabel(rule.permission))}` : ''}</span>
    </div>`).join('')}</div>` : ''}${tech}</details>`;
  }

  function pluginSuiteRow(plugin) {
    const shared = pluginIsShared(plugin);
    const lifecycle = !shared && plugin.manageable_lifecycle !== false;
    const writable = Boolean(plugin.has_schema && pluginFields(plugin).length);
    const toggle = lifecycle
      ? `<button class="btn btn--small btn--temporary" type="button" title="仅本次运行生效，重启后自动恢复" aria-label="${plugin.running ? '临时停用' : '临时启用'} ${esc(pluginDisplayTitle(plugin))}（仅本次运行生效）" data-action="plugin-toggle" data-id="${esc(plugin.id)}" data-running="${plugin.running ? 'true' : 'false'}">${plugin.running ? '临时停用' : '临时启用'}</button>`
      : '';
    return `<div class="plugin-suite-row ${shared ? 'plugin-suite-row--shared' : ''}" data-suite-row="${esc(plugin.id)}">
      <div class="plugin-suite-row__head">
        <div class="plugin-suite-row__title">
          <strong>${esc(pluginDisplayTitle(plugin))}</strong>
          <code>${esc(plugin.id)}</code>
          ${shared ? '<span class="plugin-suite-row__flag">共享资源配置</span>' : ''}
        </div>
        ${pluginStatusHTML(plugin, true)}
        <div class="plugin-suite-row__actions">
          ${toggle}
          <button class="btn btn--small btn--config" type="button" data-action="plugin-config" data-id="${esc(plugin.id)}" ${writable ? '' : 'disabled aria-disabled="true" title="该子功能没有可编辑设置"'}>${esc(pluginActionLabel(plugin))}</button>
        </div>
      </div>
      ${pluginRulesHTML(plugin, true, false)}
    </div>`;
  }

  function pluginSuiteCard(group, visibleItems, expanded, filtered) {
    const meta = group.meta;
    const items = group.items;
    const stateInfo = suiteState({ items });
    const preview = visibleItems.slice(0, 3);
    const extra = visibleItems.length - preview.length;
    const tags = preview.map((plugin) => `<span class="plugin-suite__tag">${esc(pluginDisplayTitle(plugin))}</span>`).join('')
      + (extra > 0 ? `<span class="plugin-suite__tag plugin-suite__tag--more">+${extra}</span>` : '');
    const countText = filtered ? `子功能 (${visibleItems.length}/${items.length})` : `子功能 (${items.length})`;
    const toggleDisabled = filtered ? ' disabled aria-disabled="true" title="筛选时自动展开命中子功能"' : '';
    const children = expanded ? `<div class="plugin-suite__children" id="suite-children-${esc(meta.key)}">${visibleItems.map(pluginSuiteRow).join('')}</div>` : '';
    return `<article class="plugin-card plugin-card--suite ${expanded ? 'is-expanded' : ''}" data-audit-card data-suite-card="${esc(meta.key)}">
      <div class="plugin-card__head">
        <div class="plugin-card__title">
          <h3 class="plugin-card__name">${esc(meta.title)}</h3>
          <p class="plugin-card__id">${esc(meta.marker)}</p>
        </div>
        <div class="plugin-suite__state">
          <span class="plugin-status ${stateInfo.statusClass}"><span class="plugin-status__dot"></span>${stateInfo.statusText}</span>
          ${stateInfo.note ? `<span class="plugin-suite__note">${esc(stateInfo.note)}</span>` : ''}
        </div>
      </div>
      <p class="plugin-card__desc">${esc(meta.description)}</p>
      <div class="plugin-suite__tags">${tags}</div>
      ${children}
      <div class="plugin-card__foot">
        <span class="plugin-card__meta">${items.length} 项子功能</span>
        <div class="plugin-card__actions">
          <button class="btn btn--small btn--suite-toggle" type="button" data-action="suite-toggle" data-suite="${esc(meta.key)}" aria-expanded="${expanded}"${toggleDisabled}>${expanded ? '收起' : countText}</button>
          <button class="btn btn--small btn--config" type="button" data-action="plugin-config" data-suite="${esc(meta.key)}">配置</button>
        </div>
      </div>
    </article>`;
  }

  // 阶段 P：卡片 FLIP 重排。First 记录坐标 → mutate 重绘 → Invert & Play 用
  // Web Animations API 驱动 transform / opacity（不触碰任何内联样式）。
  function prefersReducedMotion() {
    return Boolean(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  }

  function flipPluginList(mutate) {
    const root = ROOT.querySelector('#view-root');
    if (!root || prefersReducedMotion()) {
      mutate();
      return;
    }
    const before = new Map();
    root.querySelectorAll('[data-suite-card], [data-suite-row], .plugin-card').forEach((el) => {
      const key = el.dataset.suiteCard || el.dataset.suiteRow || el.dataset.pluginId || '';
      if (key) before.set(key, el.getBoundingClientRect());
    });
    mutate();
    const after = ROOT.querySelector('#view-root');
    if (!after) return;
    after.querySelectorAll('[data-suite-card], [data-suite-row], .plugin-card').forEach((el) => {
      const key = el.dataset.suiteCard || el.dataset.suiteRow || el.dataset.pluginId || '';
      if (!key) return;
      const rect = el.getBoundingClientRect();
      const prev = before.get(key);
      if (!prev) {
        el.animate(
          [{ opacity: 0, transform: 'translateY(8px)' }, { opacity: 1, transform: 'none' }],
          { duration: 220, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' },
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

  function renderPluginList() {
    const list = ROOT.querySelector('#plugin-list');
    const summary = ROOT.querySelector('#plugin-summary-text');
    const visibleSummary = ROOT.querySelector('#plugin-summary-visible');
    if (!list || !state.plugins) return;
    const plugins = state.plugins.plugins || [];
    const groups = buildPluginGroups(plugins);
    const totals = pluginMatchesSummary(plugins);
    const layout = state.filters.layout === 'flat' ? 'flat' : 'suite';
    const filtered = Boolean(state.filters.query.trim() || state.filters.mode !== 'all');
    if (summary) {
      summary.innerHTML = layout === 'suite'
        ? `<strong>${groups.length}</strong> 个插件组 · <strong>${totals.pluginTotal}</strong> 个运行模块 · <strong>${totals.sharedTotal}</strong> 项共享配置`
        : `<strong>${totals.pluginTotal}</strong> 个插件 · <strong>${totals.sharedTotal}</strong> 项共享配置`;
    }
    if (layout === 'flat') {
      list.className = 'plugin-list';
      const visible = plugins.filter(pluginMatches).sort((a, b) => (a.id || '').localeCompare(b.id || ''));
      if (visibleSummary) visibleSummary.textContent = filtered ? `筛选后 ${visible.length} 项` : '';
      if (!visible.length) {
        list.innerHTML = `<div class="panel" data-audit-card><div class="empty-state"><strong>没有匹配的插件</strong><span>换一个关键词或筛选条件。</span></div></div>`;
        return;
      }
      list.innerHTML = visible.map(pluginCard).join('');
      return;
    }

    list.className = 'plugin-list plugin-list--suites';
    const query = state.filters.query.trim().toLowerCase();
    const mode = state.filters.mode;
    const visibleGroups = [];
    let visibleCount = 0;
    for (const group of groups) {
      if (group.kind === 'plugin') {
        if (!pluginMatches(group.plugin)) continue;
        visibleGroups.push({ group, items: [group.plugin], expanded: false });
        visibleCount += 1;
        continue;
      }
      const metaHit = query && suiteMetaMatches(group.meta);
      const titleHit = Boolean(query && !metaHit && group.items.some((plugin) => pluginTitleMatches(plugin) && pluginMatchesMode(plugin)));
      const items = group.items.filter((plugin) => {
        if (query && !metaHit) {
          if (titleHit) {
            if (!pluginTitleMatches(plugin)) return false;
          } else if (!pluginQueryMatches(plugin)) {
            return false;
          }
        }
        return pluginMatchesMode(plugin);
      });
      if ((query || mode !== 'all') && !metaHit && !items.length) continue;
      if (!items.length) continue;
      const expanded = filtered || Boolean(state.filters.expanded[group.key]);
      visibleGroups.push({ group, items, expanded });
      visibleCount += items.length;
    }
    if (visibleSummary) visibleSummary.textContent = filtered ? `筛选后 ${visibleCount} 个模块` : '';
    if (!visibleGroups.length) {
      list.innerHTML = `<div class="panel" data-audit-card><div class="empty-state"><strong>没有匹配的插件组</strong><span>换一个关键词或筛选条件。</span></div></div>`;
      return;
    }
    list.innerHTML = visibleGroups.map(({ group, items, expanded }) => group.kind === 'suite'
      ? pluginSuiteCard(group, items, expanded, filtered)
      : pluginCard(group.plugin, true)).join('');
  }

  function pluginCapabilityLabel(capability) {
    const labels = { messages: '消息', storage: '存储', render: '渲染', webpage: '网页' };
    return labels[capability] || capability;
  }

  function pluginEventLabel(event) {
    const labels = {
      'message': '消息',
      'notice.group_increase': '入群通知',
      'notice.group_decrease': '退群通知',
      'notice.group_admin': '群管理通知',
      'request': '请求',
    };
    return labels[event] || event || '事件';
  }

  function pluginTechHTML(plugin, capabilities) {
    const items = [];
    if (capabilities.length) items.push(`能力：${capabilities.map(pluginCapabilityLabel).join('、')}`);
    if (plugin.tasks) items.push(`${fmtInt(plugin.tasks)} 个后台任务`);
    if (plugin.version) items.push(`版本 ${plugin.version}`);
    if (plugin.priority) items.push(`优先级 ${plugin.priority}`);
    return items.length ? `<p class="plugin-card__tech">${esc(items.join(' · '))}</p>` : '';
  }

  function pluginCard(plugin, compact = false) {
    const shared = pluginIsShared(plugin);
    const lifecycle = !shared && plugin.manageable_lifecycle !== false;
    const fields = pluginFields(plugin);
    const writable = Boolean(plugin.has_schema && fields.length);
    const status = pluginStatusHTML(plugin);
    const rulesHTML = pluginRulesHTML(plugin);
    const toggleHTML = lifecycle
      ? `<button class="btn btn--small btn--temporary" type="button" title="仅本次运行生效，重启后自动恢复" aria-label="${plugin.running ? '临时停用' : '临时启用'} ${esc(pluginDisplayTitle(plugin))}（仅本次运行生效）" data-action="plugin-toggle" data-id="${esc(plugin.id)}" data-running="${plugin.running ? 'true' : 'false'}">${plugin.running ? '临时停用' : '临时启用'}</button>`
      : '';
    const footMeta = writable ? (compact ? '立即生效' : '修改后立即生效') : '只读插件信息';
    return `<article class="plugin-card ${(plugin.running || shared) ? '' : 'is-off'} ${shared ? 'plugin-card--shared' : ''}" data-audit-card data-plugin-card="${esc(plugin.id)}">
      <div class="plugin-card__head">
        <div class="plugin-card__title">
          <h3 class="plugin-card__name">${esc(pluginDisplayTitle(plugin))}</h3>
          <p class="plugin-card__id">${esc(plugin.id)}</p>
        </div>
        ${status}
      </div>
      <p class="plugin-card__desc">${esc(pluginDescription(plugin))}</p>
      ${rulesHTML}
      <div class="plugin-card__foot">
        <span class="plugin-card__meta">${footMeta}</span>
        <div class="plugin-card__actions">
          ${toggleHTML}
          <button class="btn btn--small btn--config" type="button" data-action="plugin-config" data-id="${esc(plugin.id)}" ${writable ? '' : 'disabled aria-disabled="true" title="该插件没有可编辑设置"'}>${esc(pluginActionLabel(plugin))}</button>
        </div>
      </div>
    </article>`;
  }

  function permissionLabel(permission) {
    const map = { master: '主人', admin: '管理', user: '用户', public: '公开', none: '无' };
    return map[permission] || permission || '';
  }

  async function togglePlugin(id, running) {
    const button = ROOT.querySelector(`[data-action="plugin-toggle"][data-id="${cssEscape(id)}"]`);
    if (button) button.disabled = true;
    const plugin = state.plugins && state.plugins.plugins.find((item) => item.id === id);
    const name = plugin ? pluginDisplayTitle(plugin) : id;
    try {
      await api(`/api/plugins/${encodeURIComponent(id)}/${running ? 'disable' : 'enable'}`, { method: 'POST' });
      showToast(`${name} 已${running ? '临时停用' : '临时启用'} · 仅本次运行生效`, 'good');
      await loadPlugins();
      await loadOverview();
    } catch (error) {
      if (error.status !== 401) showToast(pluginErrorText(error), 'bad');
    } finally {
      if (button) button.disabled = false;
    }
  }

  function pluginErrorText(error) {
    if (error.code === 'lifecycle_unmanaged') return '共享资源配置没有插件生命周期，不能启用或停用。';
    if (error.status === 403) return '操作被来源/CSRF 校验拒绝，请从本机控制台重试。';
    if (error.status === 409) return '插件操作失败：请查看 Otonashi 日志（可能不是可重入插件）。';
    if (error.status === 404) return '插件不在当前装配中。';
    return error.message || '插件操作失败。';
  }

  function cssEscape(value) {
    if (window.CSS && typeof window.CSS.escape === 'function') return window.CSS.escape(value);
    return String(value).replace(/["\\]/g, '\\$&');
  }

export {
  prefersReducedMotion,
  flipPluginList,
  PLUGIN_SHARED_IDS,
  PLUGIN_TITLES,
  PLUGIN_DESCRIPTIONS,
  PLUGIN_SUITES,
  PLUGIN_GROUP_ORDER,
  loadPlugins,
  renderPluginsView,
  pluginFields,
  pluginIsShared,
  navPluginCount,
  pluginDisplayTitle,
  pluginDescription,
  pluginIsSingleSwitch,
  pluginActionLabel,
  suiteForPluginId,
  pluginTitleMatches,
  pluginQueryMatches,
  pluginMatchesMode,
  pluginMatches,
  suiteMetaMatches,
  buildPluginGroups,
  pluginMatchesSummary,
  suiteState,
  pluginStatusHTML,
  pluginRulesHTML,
  pluginSuiteRow,
  pluginSuiteCard,
  renderPluginList,
  pluginCapabilityLabel,
  pluginEventLabel,
  pluginTechHTML,
  pluginCard,
  permissionLabel,
  togglePlugin,
  pluginErrorText,
  cssEscape,
};
