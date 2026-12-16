import { ROOT, state, esc, api, showToast } from './app-core.js';

  const HELP_PATH = '/api/help/card';
  let helpSeq = 0;

  function renderIfCurrent() {
    if (state.view === 'help') renderHelpView();
  }

  async function loadHelp({ render = true } = {}) {
    const seq = ++helpSeq;
    state.help = { loading: true, image: false, text: '', reason: '', cached: false, elapsed_ms: 0 };
    if (render) renderIfCurrent();
    try {
      const payload = await api(`${HELP_PATH}?format=json`);
      if (seq !== helpSeq) return false;
      state.help = {
        loading: false,
        image: Boolean(payload && payload.image),
        text: String((payload && payload.text) || ''),
        reason: String((payload && payload.reason) || ''),
        cached: Boolean(payload && payload.cached),
        elapsed_ms: Number(payload && payload.elapsed_ms) || 0,
      };
      if (render) renderIfCurrent();
      return true;
    } catch (error) {
      if (seq !== helpSeq) return false;
      state.help = {
        loading: false,
        error: (error && error.message) || '帮助卡片加载失败。',
        status: (error && error.status) || 0,
      };
      if (render) renderIfCurrent();
      return false;
    }
  }

  function renderHelpView() {
    const root = ROOT.querySelector('#view-root');
    if (!root) return;
    const help = state.help;
    if (!help || help.loading) {
      root.innerHTML = `
        <div class="panel" data-audit-card>
          <div class="boot boot--compact" role="status">
            <p class="boot__title">音无帮助</p>
            <p class="boot__hint">正在渲染只读卡片…</p>
            <span class="boot__line" aria-hidden="true"></span>
          </div>
        </div>`;
      return;
    }
    if (help.error) {
      root.innerHTML = `
        <div class="view help-view">
          <section class="panel help-toolbar" data-audit-card>
            ${helpToolbarHTML(help)}
          </section>
          <section class="panel" data-audit-card>
            <div class="empty-state">
              <strong>帮助卡片暂时不可用</strong>
              <span>${esc(help.error)}</span>
              <button class="btn" type="button" data-action="help-refresh">重新渲染</button>
            </div>
          </section>
        </div>`;
      return;
    }
    const imageState = help.cached ? '缓存命中' : '冷启动';
    root.innerHTML = `
      <div class="view help-view">
        <section class="panel help-toolbar" data-audit-card>
          ${helpToolbarHTML(help)}
        </section>
        <section class="panel help-stage ${help.image ? '' : 'help-stage--text'}" data-help-card data-audit-card>
          ${help.reason ? `<p class="help-note help-note--warn">${esc(help.reason)}</p>` : ''}
          ${help.image ? `
            <div class="help-stage__frame">
              <img class="help-image" src="${HELP_PATH}?format=image" alt="音无帮助卡片" data-help-image loading="eager" decoding="async">
            </div>
            <p class="help-image-error is-hidden" data-help-image-error>图片未能载入，已展开下方文本兜底。</p>
          ` : ''}
          <p class="help-stage__meta">
            <span data-help-image-state>${help.image ? 'PNG · 只读渲染' : '文本兜底'}</span>
            <span>${esc(imageState)}</span>
            <span>${help.elapsed_ms} ms</span>
          </p>
        </section>
        <details class="help-fallback ${help.image ? '' : 'help-fallback--primary'}" data-help-fallback ${help.image ? '' : 'open'}>
          <summary>文本兜底 · ${esc(help.text.length)} 字符</summary>
          <pre class="help-fallback__text">${esc(help.text)}</pre>
        </details>
      </div>`;
    bindHelpImage();
  }

  function helpToolbarHTML(help) {
    return `
      <div class="panel__head">
        <div>
          <h2>音无帮助</h2>
          <p>与群聊/私聊发送的 <code>#音无帮助</code> 同源，只渲染不发送；默认取第一个可用账号的私聊场景。</p>
        </div>
        <div class="panel__head-side">
          <span class="badge">只读</span>
          <button class="btn btn--ghost" type="button" data-action="help-refresh" ${help.loading ? 'disabled' : ''}>刷新</button>
        </div>
      </div>
      <div class="help-toolbar__meta">
        <span>不展示群成员</span>
        <span>不读取账号 ID</span>
        <span>失败时保留文本菜单</span>
      </div>`;
  }

  function bindHelpImage() {
    const image = ROOT.querySelector('[data-help-image]');
    if (!image) return;
    image.addEventListener('error', () => {
      const card = ROOT.querySelector('[data-help-card]');
      if (card) card.classList.add('is-image-missing');
      const note = ROOT.querySelector('[data-help-image-error]');
      if (note) note.classList.remove('is-hidden');
      const fallback = ROOT.querySelector('[data-help-fallback]');
      if (fallback) fallback.open = true;
      const status = ROOT.querySelector('[data-help-image-state]');
      if (status) status.textContent = '图片不可用';
    });
  }

  async function reloadHelp() {
    if (!state.help || state.help.loading) return false;
    state.help = { ...state.help, loading: true };
    renderIfCurrent();
    const ok = await loadHelp({ render: true });
    if (ok && state.help && state.help.image) showToast('帮助卡片已重新渲染。', 'good', 2200);
    else if (ok) showToast((state.help && state.help.reason) || '帮助卡片已降级为文本兜底。', 'warn', 3200);
    else if (state.help && state.help.status !== 401) showToast(state.help.error || '帮助卡片刷新失败。', 'bad');
    return ok;
  }

  export {
    loadHelp,
    renderHelpView,
    reloadHelp,
  };
