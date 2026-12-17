import { ROOT, state, esc, api, showToast } from './app-core.js';

  const SETUP_PATH = '/api/system/setup';
  const DEFAULT_ONEBOT_URL = 'ws://127.0.0.1:3001/';
  const DEFAULT_RENDER_URL = 'http://127.0.0.1:8080';

  function blankWizard() {
    return {
      available: true,
      loading: false,
      error: '',
      onebot_url: '',
      has_access_token: false,
      render_url: DEFAULT_RENDER_URL,
      needs_setup: false,
      saving: false,
      savingError: '',
      saved: false,
      successMessage: '',
      draft: null,
    };
  }

  function normalizeSetup(payload) {
    const data = payload && typeof payload === 'object' ? payload : {};
    return {
      ...blankWizard(),
      loading: false,
      onebot_url: typeof data.onebot_url === 'string' ? data.onebot_url : '',
      has_access_token: Boolean(data.has_access_token),
      render_url: typeof data.render_url === 'string' ? data.render_url : '',
      needs_setup: Boolean(data.needs_setup),
    };
  }

  async function loadWizard(options = {}) {
    if (!state.wizard) state.wizard = { ...blankWizard(), loading: true };
    else state.wizard = { ...state.wizard, loading: true };
    if (options.render !== false && state.view === 'wizard') renderWizardView();
    try {
      const payload = await api(SETUP_PATH);
      state.wizard = normalizeSetup(payload);
      if (options.render !== false && state.view === 'wizard') renderWizardView();
      return true;
    } catch (error) {
      if (error && error.status === 401) throw error;
      const unavailable = Boolean(error && error.status === 503);
      state.wizard = {
        ...blankWizard(),
        available: !unavailable,
        error: (error && error.message) || '首次向导配置加载失败。',
        status: (error && error.status) || 0,
      };
      if (options.render !== false && state.view === 'wizard') renderWizardView();
      return false;
    }
  }

  function currentDraft() {
    const saved = state.wizard || blankWizard();
    if (saved.draft) return saved.draft;
    return {
      onebot_url: saved.onebot_url || DEFAULT_ONEBOT_URL,
      access_token: '',
      render_url: saved.render_url || DEFAULT_RENDER_URL,
    };
  }

  function readFormDraft() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return null;
    const onebot = root.querySelector('#setup-onebot-url');
    const token = root.querySelector('#setup-access-token');
    const render = root.querySelector('#setup-render-url');
    if (!onebot || !token || !render) return null;
    return {
      onebot_url: onebot.value.trim(),
      access_token: token.value,
      render_url: render.value.trim(),
    };
  }

  function renderWizardView() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    const wizard = state.wizard;
    if (!wizard || wizard.loading) {
      root.innerHTML = `<div class="panel" data-audit-card><div class="boot boot--compact" role="status">
        <p class="boot__title">首次向导</p>
        <p class="boot__hint">正在读取本机配置…</p>
        <span class="boot__line" aria-hidden="true"></span>
      </div></div>`;
      return;
    }
    if (wizard.error) {
      root.innerHTML = `<div class="view wizard-view">
        <section class="panel" data-audit-card>
          <div class="empty-state">
            <strong>首次向导暂时不可用</strong>
            <span>${esc(wizard.error)}</span>
            <button class="btn" type="button" data-action="wizard-reload">重新读取</button>
          </div>
        </section>
      </div>`;
      return;
    }
    const draft = currentDraft();
    const tokenHint = wizard.has_access_token
      ? '当前已有访问令牌，出于安全不会回显；留空保存将保持原值不变。'
      : '当前尚未配置访问令牌，请填写与协议端一致的 OneBot Access Token。';
    const statusBadge = wizard.saved
      ? '<span class="badge badge--hot">已保存 · 待重启</span>'
      : wizard.needs_setup
        ? '<span class="badge badge--restart">尚待完成</span>'
        : '<span class="badge badge--hot">配置就绪</span>';
    const callout = wizard.saved
      ? ''
      : wizard.needs_setup
        ? '<div class="wizard-callout wizard-callout--warn">检测到当前配置尚未完成首次引导：请补全 OneBot 与渲染服务设置后保存，并重启音无生效。</div>'
        : '<div class="wizard-callout wizard-callout--ok">OneBot 与渲染服务配置已就绪；如需调整可直接修改下方字段并保存。</div>';
    const successPanel = wizard.saved
      ? `<section class="panel wizard-success" data-audit-card role="status" aria-live="polite">
          <div class="wizard-success__head"><span class="badge badge--hot">已保存</span><strong>${esc(wizard.successMessage || '配置已保存，请重启音无生效')}</strong></div>
          <p>请关闭当前音无窗口，然后重新双击 <code>otonashi.exe</code> 启动，新的 OneBot 与渲染服务配置才会生效。</p>
        </section>`
      : '';
    root.innerHTML = `<div class="view wizard-view">
      <section class="panel wizard-hero" data-audit-card>
        <div class="panel__head">
          <div>
            <p class="eyebrow">FIRST-RUN SETUP</p>
            <h2>首次向导 · 连接与渲染</h2>
            <p>只写入 <code>onebot.url</code>、<code>onebot.access_token</code> 与 <code>render.url</code> 三个白名单字段；其他配置与注释保持不变。</p>
          </div>
          <div class="panel__head-side">
            ${statusBadge}
            <button class="btn btn--ghost" type="button" data-action="wizard-reload">重新读取</button>
          </div>
        </div>
        ${callout}
      </section>
      ${successPanel}
      <section class="panel wizard-card" data-audit-card>
        <form class="wizard-form" id="setup-form" autocomplete="off" novalidate>
          <div class="wizard-field">
            <label class="field-label" for="setup-onebot-url">OneBot v11 WS 地址</label>
            <input class="input" id="setup-onebot-url" name="onebot_url" type="text" spellcheck="false" placeholder="${DEFAULT_ONEBOT_URL}" value="${esc(draft.onebot_url)}">
            <p class="wizard-hint">必须是以 <code>ws://</code> 或 <code>wss://</code> 开头的绝对地址，与协议端（NapCat / Lagrange / SnowLuma 等）保持一致。</p>
          </div>
          <div class="wizard-field">
            <label class="field-label" for="setup-access-token">OneBot Access Token</label>
            <div class="wizard-token-row">
              <input class="input" id="setup-access-token" name="access_token" type="password" autocomplete="new-password" spellcheck="false" placeholder="${wizard.has_access_token ? '已配置，留空保持不变' : '请输入与协议端一致的 Access Token'}" value="">
              <span class="pill ${wizard.has_access_token ? 'pill--good' : 'pill--warn'}">${wizard.has_access_token ? '已配置' : '未配置'}</span>
            </div>
            <p class="wizard-hint">${tokenHint}</p>
          </div>
          <div class="wizard-field">
            <label class="field-label" for="setup-render-url">渲染服务地址</label>
            <input class="input" id="setup-render-url" name="render_url" type="text" spellcheck="false" placeholder="${DEFAULT_RENDER_URL}" value="${esc(draft.render_url)}">
            <p class="wizard-hint">go-render 的 HTTP 地址，必须是以 <code>http://</code> 或 <code>https://</code> 开头的绝对地址；默认 <code>${DEFAULT_RENDER_URL}</code>。</p>
          </div>
          ${wizard.savingError ? `<p class="form-error" role="alert">${esc(wizard.savingError)}</p>` : ''}
          <div class="wizard-actions">
            <button class="btn btn--primary" type="submit" data-action="wizard-save" ${wizard.saving ? 'disabled' : ''}>${wizard.saving ? '正在保存…' : '保存配置'}</button>
            <span class="wizard-hint">保存不会热重连；请保存后关闭并重新双击 <code>otonashi.exe</code> 生效。</span>
          </div>
        </form>
      </section>
      <section class="panel wizard-steps" data-audit-card>
        <h3>生效步骤</h3>
        <ol>
          <li>确认协议端已按上面的 WS 地址与 Access Token 启动。</li>
          <li>确认 go-render 已在渲染服务地址监听。</li>
          <li>点击「保存配置」，看到成功提示后关闭当前音无窗口。</li>
          <li>重新双击 <code>otonashi.exe</code> 启动，配置即生效。</li>
        </ol>
      </section>
    </div>`;
    const tokenInput = root.querySelector('#setup-access-token');
    if (tokenInput && draft.access_token) tokenInput.value = draft.access_token;
  }

  async function saveWizard() {
    const wizard = state.wizard;
    if (!wizard || wizard.saving || wizard.error) return false;
    const draft = readFormDraft();
    if (!draft) return false;
    state.wizard = { ...wizard, saving: true, savingError: '', saved: false, successMessage: '', draft };
    renderWizardView();
    try {
      const payload = await api(SETUP_PATH, {
        method: 'PUT',
        body: {
          onebot_url: draft.onebot_url,
          access_token: draft.access_token,
          render_url: draft.render_url,
        },
      });
      const message = payload && payload.message ? String(payload.message) : '配置已保存，请重启音无生效';
      state.wizard = {
        ...state.wizard,
        saving: false,
        saved: true,
        savingError: '',
        successMessage: message,
        draft: null,
        onebot_url: draft.onebot_url,
        render_url: draft.render_url,
        has_access_token: Boolean(wizard.has_access_token) || draft.access_token.trim() !== '',
        needs_setup: false,
      };
      renderWizardView();
      showToast(message, 'good', 4200);
      return true;
    } catch (error) {
      if (error && error.status === 401) return false;
      state.wizard = {
        ...state.wizard,
        saving: false,
        saved: false,
        savingError: (error && error.message) || '配置保存失败，请稍后重试。',
        draft,
      };
      renderWizardView();
      showToast(state.wizard.savingError, 'bad', 4600);
      return false;
    }
  }

  async function reloadWizard() {
    if (state.wizard && state.wizard.saving) return false;
    const ok = await loadWizard({ render: true });
    if (ok) showToast('首次向导配置已重新读取。', 'good', 2200);
    else if (state.wizard && state.wizard.status !== 401) showToast(state.wizard.error || '读取失败。', 'bad', 4200);
    return ok;
  }

export {
  SETUP_PATH,
  DEFAULT_ONEBOT_URL,
  DEFAULT_RENDER_URL,
  blankWizard,
  normalizeSetup,
  loadWizard,
  currentDraft,
  readFormDraft,
  renderWizardView,
  saveWizard,
  reloadWizard,
};
