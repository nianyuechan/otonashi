import { ROOT, api, showToast } from './app-core.js';

  const labels = {
    connected: '已连接', online: '在线账号', mode: '连接模式',
    ready: '主池就绪', browser_alive: '浏览器存活', workers: '工作线程', webpage: '网页池',
    backend: '存储后端', database_bytes: '主库大小', wal_bytes: 'WAL 大小',
    no_proxy_count: 'NO_PROXY 条目', plugins: '运行插件', uptime: '运行时长',
    go: 'Go 版本', goroutines: '协程数', alloc_mib: '堆内存 (MiB)', revision: '构建版本',
    loopback: '仅回环监听', token_configured: '有效令牌已配置', masters: '已配置主人',
  };

  function node(tag, className, value) {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (value !== undefined) el.textContent = String(value);
    return el;
  }

  function metric(key, value) {
    if (key.endsWith('_bytes')) {
      const unit = value >= 1048576 ? 'MiB' : value >= 1024 ? 'KiB' : 'B';
      const size = unit === 'MiB' ? (value / 1048576).toFixed(2) : unit === 'KiB' ? (value / 1024).toFixed(1) : value;
      return size + ' ' + unit;
    }
    if (key === 'webpage') return ({ ready: '已就绪', disabled: '未启用', not_ready: '未就绪' })[value] || '未上报';
    if (typeof value === 'boolean') return value ? '是' : '否';
    return value;
  }

  function diagnosticCard(check) {
    const status = check.status === 'ok' ? 'ok' : check.status === 'warn' ? 'warn' : 'error';
    const card = node('article', 'panel diag-card diag-' + status);
    const head = node('header', 'diag-row');
    head.append(node('h2', '', check.title), node('span', 'diag-badge', { ok: '正常', warn: '需留意', error: '异常' }[status]));
    const list = node('dl', 'diag-metrics');
    for (const [key, value] of Object.entries(check.metrics)) {
      const label = key.endsWith('_tcp') ? key.slice(0, -4) + ' 可达' : labels[key] || key;
      list.append(node('dt', '', label), node('dd', '', metric(key, value)));
    }
    card.append(head, node('p', 'diag-summary', check.summary), list);
    if (status !== 'ok' && check.suggestion) card.append(node('p', 'diag-advice', check.suggestion));
    return card;
  }

  function renderDiagnosticsView() {
    const root = ROOT.querySelector('#view-root');
    const banner = node('section', 'panel diag-banner diag-row');
    const info = node('div', 'diag-info');
    const title = node('h2');
    const time = node('p', 'diag-summary');
    info.append(title, time);
    const run = node('button', 'btn btn--primary');
    run.id = 'diag-run';
    const copy = node('button', 'btn', '复制脱敏诊断报告');
    const grid = node('div', 'diag-grid');
    const manual = node('textarea', 'diag-manual');
    manual.readOnly = true;
    manual.hidden = true;
    manual.setAttribute('aria-label', '脱敏报告，可手动复制');
    banner.append(info, run, copy);
    root.replaceChildren(banner, manual, grid);
    let report = null;

    async function refresh() {
      if (run.disabled) return;
      run.disabled = copy.disabled = true;
      manual.hidden = true;
      run.textContent = '体检中…';
      title.textContent = '正在检查运行环境';
      grid.setAttribute('aria-busy', 'true');
      try {
        const data = await api('/api/diagnostics');
        if (!banner.isConnected) return;
        grid.replaceChildren(...data.checks.map(diagnosticCard));
        report = data;
        const normal = data.checks.filter((item) => item.status === 'ok').length;
        const summary = { healthy: '环境正常', degraded: '部分项目需留意', unhealthy: '发现异常' };
        title.textContent = summary[data.overall_status] + ' · ' + normal + ' / ' + data.checks.length + ' 项正常';
        time.textContent = '上次检查 ' + data.checked_at.slice(0, 19).replace('T', ' ') + '（北京时间） · ' + data.duration_ms + ' ms';
      } catch {
        title.textContent = report ? '刷新失败，仍显示上次结果' : '体检失败，请重试';
      } finally {
        grid.setAttribute('aria-busy', 'false');
        run.textContent = '重新体检';
        run.disabled = false;
        copy.disabled = !report;
      }
    }

    run.addEventListener('click', refresh);
    copy.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(report.plain_summary);
        if (banner.isConnected) showToast('已复制脱敏诊断报告。', 'good', 2200);
      } catch {
        manual.value = report.plain_summary;
        manual.hidden = false;
        manual.select();
        if (banner.isConnected) showToast('浏览器未允许自动复制，请手动复制选中的报告。', 'warn');
      }
    });
    refresh();
  }

export { renderDiagnosticsView };
