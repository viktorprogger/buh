(() => {
  const selected = () => [...document.querySelectorAll('[data-entrepreneur-select]:checked')]
    .map((checkbox) => ({
      id: checkbox.value,
      name: checkbox.closest('tr').dataset.entrepreneurName,
    }));
  const update = () => {
    const count = selected().length;
    document.querySelectorAll('[data-selected-count]').forEach((element) => {
      element.textContent = count;
    });
    document.querySelectorAll('[data-download-type]').forEach((button) => {
      button.disabled = !count;
    });
  };
  const filename = (response) => {
    const disposition = response.headers.get('Content-Disposition') || '';
    const match = disposition.match(/filename\*?=(?:UTF-8''|\"?)([^\";]+)/i);
    return match ? decodeURIComponent(match[1].replace(/\"/g, '')) : 'uplatnice.zip';
  };
  const replaceCount = (template, count) => template.replace('{count}', count);
  const pluralCount = (value, count) => {
    const language = document.documentElement.lang || 'sr';
    if (language === 'sr' || language === 'ru') {
      const teen = count % 100 >= 11 && count % 100 <= 14;
      const form = teen ? 'many' : count % 10 === 1 ? 'one' : count % 10 >= 2 && count % 10 <= 4 ? 'few' : 'many';
      return replaceCount(value.dataset[`fileCount${form[0].toUpperCase()}${form.slice(1)}`], count);
    }
    const form = count === 1 ? 'one' : 'other';
    return replaceCount(value.dataset[`fileCount${form[0].toUpperCase()}${form.slice(1)}`], count);
  };
  const setStatus = (row, state, label) => {
    const marker = row.querySelector('[data-status-marker]');
    marker.className = state === 'success'
      ? 'text-green-600'
      : state === 'missing' || state === 'error'
        ? 'text-red-600'
        : 'animate-pulse text-gray-500';
    marker.textContent = state === 'success' ? '✓' : state === 'missing' || state === 'error' ? '✕' : '…';
    row.querySelector('[data-status-label]').textContent = label;
  };
  let modalGeneration = 0;
  const run = async (item, type, row, strings, generation) => {
    const isCurrent = () => generation === modalGeneration;
    if (isCurrent()) setStatus(row, 'processing', strings.processing);
    try {
      const response = await fetch(`/a/entrepreneurs/${encodeURIComponent(item.id)}/slips/download?type=${encodeURIComponent(type)}`, {
        method: 'POST',
        headers: { 'X-Requested-With': 'XMLHttpRequest' },
      });
      if (response.status === 401) {
        window.location.assign('/login');
        return 'error';
      }
      if (response.status === 404) {
        if (isCurrent()) {
          row.dataset.state = 'missing';
          setStatus(row, 'missing', strings.missing);
          row.querySelector('[data-count]').textContent = pluralCount(row.parentElement, 0);
        }
        return 'missing';
      }
      if (!response.ok) throw new Error('http');
      const contentType = (response.headers.get('Content-Type') || '').toLowerCase();
      if (contentType.includes('application/json')) {
        const payload = await response.clone().json();
        if (payload.code === 'missing') {
          if (isCurrent()) {
            row.dataset.state = 'missing';
            setStatus(row, 'missing', strings.missing);
            row.querySelector('[data-count]').textContent = pluralCount(row.parentElement, 0);
          }
          return 'missing';
        }
        throw new Error('json');
      }
      if (!contentType.includes('application/zip')) throw new Error('unexpected-content-type');
      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = url;
      link.download = filename(response);
      link.click();
      URL.revokeObjectURL(url);
      const count = Number(response.headers.get('X-Slip-Count') || 0);
      if (isCurrent()) {
        row.dataset.state = 'success';
        setStatus(row, 'success', strings.success);
        row.querySelector('[data-count]').textContent = pluralCount(row.parentElement, count);
      }
      return 'success';
    } catch (_) {
      if (isCurrent()) {
        row.dataset.state = 'error';
        setStatus(row, 'error', strings.error);
        row.querySelector('[data-count]').textContent = strings.fileCountUnavailable;
      }
      return 'error';
    }
  };
  const start = (type) => {
    const items = selected();
    const generation = ++modalGeneration;
    if (!items.length) return;
    const modal = document.querySelector('#bulk-download-modal');
    const rows = modal.querySelector('[data-bulk-rows]');
    const summary = modal.querySelector('[data-bulk-summary]');
    const strings = rows.dataset;
    rows.replaceChildren();
    summary.textContent = '';
    modal.hidden = false;
    modal.querySelector('[data-bulk-guidance]').hidden = true;
    const domRows = items.map((item) => {
      const row = document.createElement('div');
      row.className = 'bulk-download-row flex items-center justify-between gap-4 py-3';
      const left = document.createElement('span');
      left.className = 'flex items-center gap-2';
      const status = document.createElement('span');
      status.className = 'inline-flex items-center gap-1';
      status.dataset.status = '';
      status.setAttribute('role', 'status');
      status.setAttribute('aria-live', 'polite');
      const marker = document.createElement('span');
      marker.dataset.statusMarker = '';
      marker.setAttribute('aria-hidden', 'true');
      const label = document.createElement('span');
      label.dataset.statusLabel = '';
      status.append(marker, label);
      const name = document.createElement('a');
      name.className = 'text-primary underline';
      name.href = `/a/entrepreneurs/${encodeURIComponent(item.id)}`;
      name.textContent = item.name;
      left.append(status, name);
      const count = document.createElement('span');
      count.dataset.count = '';
      count.setAttribute('aria-label', strings.fileCountAria);
      count.textContent = pluralCount(rows, 0);
      row.append(left, count);
      rows.appendChild(row);
      return row;
    });
    Promise.all(items.map((item, index) => run(item, type, domRows[index], strings, generation))).then((results) => {
      if (generation !== modalGeneration) return;
      const success = results.filter((result) => result === 'success').length;
      const missing = results.filter((result) => result === 'missing').length;
      const error = results.filter((result) => result === 'error').length;
      const part = (template, count) => replaceCount(template, count);
      const outcome = error === results.length
        ? strings.summaryAllError
        : missing + error
          ? (missing === results.length ? strings.summaryAllMissing : strings.summaryPartial)
          : strings.summaryAllSuccess;
      summary.textContent = `${part(strings.summarySuccess, success)}, ${part(strings.summaryMissing, missing)}, ${part(strings.summaryError, error)} — ${outcome}`;
      modal.querySelector('[data-bulk-guidance]').hidden = missing === 0;
    });
  };
  document.addEventListener('change', (event) => {
    if (event.target.matches('[data-entrepreneur-select]')) update();
    if (event.target.matches('#index-list thead input[type="checkbox"]')) {
      document.querySelectorAll('[data-entrepreneur-select]').forEach((checkbox) => { checkbox.checked = event.target.checked; });
      update();
    }
  });
  document.addEventListener('click', (event) => {
    const action = event.target.closest('[data-download-type]');
    if (action) start(action.dataset.downloadType);
    if (event.target.closest('[data-bulk-close]')) document.querySelector('#bulk-download-modal').hidden = true;
  });
  document.addEventListener('htmx:afterSwap', (event) => {
    if (event.detail && event.detail.target && event.detail.target.id === 'index-list') update();
  });
  document.addEventListener('DOMContentLoaded', update);
})();
