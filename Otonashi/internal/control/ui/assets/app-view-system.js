import { ROOT, state, ICONS, esc, num, text, api } from './app-core.js';
import { errorPanel } from './app.js';

  async function loadSystem(options = {}) {
    state.system = await api('/api/system/config');
    if (options.render !== false && state.view === 'system' && !state.config) renderSystemView();
  }

  const SYSTEM_GROUP_DEFS = Object.freeze([
    Object.freeze({
      key: 'base',
      title: '基础与运行边界',
      prefixes: Object.freeze(['control', 'log', 'debug', 'observability']),
      note: '修改后重启生效',
    }),
    Object.freeze({
      key: 'onebot',
      title: 'OneBot 协议接入',
      prefixes: Object.freeze(['onebot']),
      note: '修改后重启生效',
    }),
    Object.freeze({
      key: 'runtime',
      title: '渲染、存储与分发',
      prefixes: Object.freeze(['render', 'storage', 'dispatch']),
      note: '修改后重启生效',
    }),
    Object.freeze({
      key: 'permissions',
      title: '事件权限白名单',
      prefixes: Object.freeze(['plugins']),
      note: '仅 plugins.settings 热生效',
    }),
  ]);

  function systemPrefix(entry) {
    return String(entry.key || '').split('.')[0] || 'other';
  }

  function filterSystemEntries(entries, query) {
    const needle = String(query || '').trim().toLowerCase();
    if (!needle) return entries;
    return entries.filter((entry) => {
      const haystack = [entry.description, entry.key, formatSystemValue(entry.value, entry.secret)].join(' ').toLowerCase();
      return haystack.includes(needle);
    });
  }

  function systemGroupsFor(entries) {
    const buckets = new Map(SYSTEM_GROUP_DEFS.map((def) => [def.key, []]));
    const extras = [];
    entries.forEach((entry) => {
      const prefix = systemPrefix(entry);
      const def = SYSTEM_GROUP_DEFS.find((group) => group.prefixes.includes(prefix));
      if (def) buckets.get(def.key).push(entry);
      else extras.push(entry);
    });
    const groups = SYSTEM_GROUP_DEFS
      .map((def) => ({ ...def, entries: buckets.get(def.key) }))
      .filter((group) => group.entries.length);
    if (extras.length) {
      groups.push({ key: 'extensions', title: '扩展配置', note: '未归类的扩展条目', entries: extras });
    }
    return groups;
  }

  function systemKeyHTML(key) {
    return esc(key || '—').replace(/\./g, '.<wbr>');
  }

  function systemEntryHTML(entry) {
    const value = formatSystemValue(entry.value, entry.secret);
    const badges = [];
    if (!entry.restart_required) badges.push('<span class="badge badge--hot">热生效</span>');
    if (entry.secret) badges.push('<span class="badge badge--secret">已脱敏</span>');
    return `<div class="system-entry" data-system-key="${esc(entry.key || '')}">
      <div class="system-entry__main">
        <span class="system-entry__desc">${esc(entry.description || entry.key || '未命名条目')}</span>
        <span class="system-entry__key">${systemKeyHTML(entry.key)}</span>
      </div>
      <div class="system-entry__side">
        <span class="system-entry__value">${esc(value)}</span>
        ${badges.length ? `<span class="system-entry__badges">${badges.join('')}</span>` : ''}
      </div>
    </div>`;
  }

  function systemGroupsHTML(entries) {
    if (!entries.length) {
      const hasQuery = Boolean(String(state.systemQuery || '').trim());
      return `<div class="panel system-empty" data-audit-card><div class="empty-state">
        <strong>${hasQuery ? '没有匹配的运行参数' : '系统配置白名单为空'}</strong>
        <span>${hasQuery ? '试试 token、onebot 或 plugins.settings。' : '后端没有返回可展示的只读条目。'}</span>
      </div></div>`;
    }
    return systemGroupsFor(entries).map((group) => `<section class="system-group" data-system-group="${esc(group.key)}" data-audit-card>
      <div class="system-group__head">
        <h3>${esc(group.title)}</h3>
        <span class="system-group__meta">${group.entries.length} 项 · ${esc(group.note)}</span>
      </div>
      ${group.entries.map(systemEntryHTML).join('')}
    </section>`).join('');
  }

  function updateSystemGroups() {
    if (!state.system || !Array.isArray(state.system.entries)) return;
    const entries = state.system.entries;
    const filtered = filterSystemEntries(entries, state.systemQuery);
    const groups = ROOT.querySelector('#system-groups');
    if (groups) groups.innerHTML = systemGroupsHTML(filtered);
    const count = ROOT.querySelector('#system-search-count');
    if (count) count.textContent = `${filtered.length} / ${entries.length} 项`;
  }

  function renderSystemView() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    if (!state.system) {
      root.innerHTML = errorPanel('系统配置尚未载入。');
      return;
    }
    const entries = Array.isArray(state.system.entries) ? state.system.entries : [];
    const filtered = filterSystemEntries(entries, state.systemQuery);
    root.innerHTML = `
      <section class="panel system-toolbar" data-audit-card>
        <div class="panel__head">
          <div>
            <h2>运行参数快照（只读）</h2>
            <p>修改请编辑 <code>config.local.yaml</code> 并重启；仅 <code>plugins.settings</code> 支持在插件页热更新。</p>
          </div>
          <div class="panel__head-side"><span class="badge badge--restart">${num(state.system.restart_required_count)} 项需重启</span><button class="btn btn--small" type="button" data-action="system-refresh">刷新</button></div>
        </div>
        <div class="system-search-row">
          <div class="search-box system-search">${ICONS.search}<input class="input" id="system-search" type="search" autocomplete="off" spellcheck="false" placeholder="搜索中文名、YAML key 或值…" aria-label="搜索系统配置" value="${esc(state.systemQuery)}"></div>
          <span class="system-search__count" id="system-search-count">${filtered.length} / ${entries.length} 项</span>
        </div>
      </section>
      <div class="system-grid" id="system-groups">${systemGroupsHTML(filtered)}</div>`;
  }

  function formatSystemValue(value, secret) {
    if (secret) return value === '' || value === undefined || value === null ? '未设置' : '***';
    if (Array.isArray(value)) return value.length ? value.join(' · ') : '空列表';
    if (value === undefined || value === null) return '—';
    if (typeof value === 'boolean') return value ? 'true' : 'false';
    if (typeof value === 'object') {
      try { return JSON.stringify(value); } catch { return '[结构化值]'; }
    }
    if (value === '') return '—';
    return text(value);
  }

export {
  loadSystem,
  SYSTEM_GROUP_DEFS,
  systemPrefix,
  filterSystemEntries,
  systemGroupsFor,
  systemKeyHTML,
  systemEntryHTML,
  systemGroupsHTML,
  updateSystemGroups,
  renderSystemView,
  formatSystemValue,
};
