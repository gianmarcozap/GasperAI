(() => {
  if (window.__GASPER_DESIGN_DOCK__) return;
  window.__GASPER_DESIGN_DOCK__ = true;

  const host = document.createElement('div');
  host.id = 'gasper-design-dock-root';
  host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;overflow:hidden;';
  document.documentElement.appendChild(host);
  const shadow = host.attachShadow({ mode: 'open' });

  const state = {
    meta: null,
    tokens: null,
    annotations: [],
    collapsed: false,
    commentMode: false,
    drawer: null, // 'tokens' | 'comments' | 'mobile' | null
    pendingPin: null
  };

  const style = document.createElement('style');
  style.textContent = `
    * { box-sizing: border-box; font-family: 'Plus Jakarta Sans', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif; }
    .dock-wrap {
      position: fixed; bottom: 18px; left: 50%; transform: translateX(-50%);
      pointer-events: auto; display: flex; flex-direction: column; align-items: center; gap: 10px;
    }
    .dock {
      display: flex; align-items: center; gap: 6px; padding: 6px 8px;
      border-radius: 999px; background: rgba(9, 14, 28, 0.9);
      backdrop-filter: blur(18px) saturate(140%);
      border: 1px solid rgba(167, 139, 250, 0.35);
      box-shadow: 0 16px 46px rgba(0, 0, 0, 0.55), 0 0 0 1px rgba(56, 189, 248, 0.1);
      color: #f1f5f9; font-size: 12px;
    }
    .brand {
      display: inline-flex; align-items: center; gap: 6px; padding: 4px 10px 4px 8px;
      font-weight: 700; color: #f8fafc; border-right: 1px solid rgba(148, 163, 184, 0.18);
      cursor: pointer; user-select: none;
    }
    .dot {
      width: 8px; height: 8px; border-radius: 50%;
      background: linear-gradient(135deg, #a78bfa, #38bdf8);
      box-shadow: 0 0 10px #38bdf8;
    }
    .btn {
      border: 1px solid transparent; background: transparent; color: #cbd5e1;
      padding: 5px 10px; border-radius: 999px; font-size: 12px; font-weight: 600;
      cursor: pointer; display: inline-flex; align-items: center; gap: 5px;
      transition: all 0.14s ease; white-space: nowrap;
    }
    .btn:hover { background: rgba(255, 255, 255, 0.08); color: #fff; }
    .btn.active { background: rgba(167, 139, 250, 0.22); border-color: rgba(167, 139, 250, 0.5); color: #fff; }
    .btn.approve {
      background: linear-gradient(135deg, #a78bfa, #38bdf8); color: #060913; font-weight: 700;
    }
    .btn.approve:hover { filter: brightness(1.08); }
    .badge {
      font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
      font-size: 10.5px; padding: 1px 6px; border-radius: 999px;
      background: rgba(56, 189, 248, 0.16); color: #38bdf8;
    }
    .drawer {
      width: min(420px, 92vw); max-height: 62vh; overflow-y: auto;
      padding: 14px; border-radius: 16px; background: rgba(9, 14, 28, 0.94);
      backdrop-filter: blur(22px); border: 1px solid rgba(167, 139, 250, 0.34);
      box-shadow: 0 22px 60px rgba(0, 0, 0, 0.65); color: #e2e8f0;
    }
    .drawer-head {
      display: flex; align-items: center; justify-content: space-between;
      font-weight: 700; font-size: 13px; margin-bottom: 10px;
      padding-bottom: 8px; border-bottom: 1px solid rgba(148, 163, 184, 0.14);
    }
    .swatch-grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 8px; }
    .swatch {
      display: flex; align-items: center; gap: 8px; padding: 6px 8px;
      border-radius: 8px; background: rgba(255, 255, 255, 0.04);
      border: 1px solid rgba(148, 163, 184, 0.12); font-size: 11px;
    }
    .swatch-box { width: 22px; height: 22px; border-radius: 6px; border: 1px solid rgba(255,255,255,0.2); flex-shrink: 0; }
    .mono { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; font-size: 11px; color: #94a3b8; }
    .note-item {
      padding: 8px 10px; border-radius: 9px; background: rgba(255,255,255,0.04);
      border: 1px solid rgba(148,163,184,0.14); margin-bottom: 6px; font-size: 12px;
    }
    .pin {
      position: fixed; width: 24px; height: 24px; border-radius: 50%;
      background: linear-gradient(135deg, #a78bfa, #38bdf8); color: #060913;
      font-weight: 800; font-size: 11px; display: flex; align-items: center; justify-content: center;
      transform: translate(-50%, -50%); pointer-events: auto; cursor: pointer;
      box-shadow: 0 4px 16px rgba(167, 139, 250, 0.6); border: 2px solid #090e1c;
    }
    .pin-popover {
      position: fixed; width: 260px; padding: 10px; border-radius: 12px;
      background: rgba(9, 14, 28, 0.96); border: 1px solid rgba(167, 139, 250, 0.45);
      box-shadow: 0 18px 46px rgba(0, 0, 0, 0.65); pointer-events: auto; color: #f8fafc;
    }
    .pin-popover textarea {
      width: 100%; min-height: 58px; background: rgba(255,255,255,0.05);
      border: 1px solid rgba(148,163,184,0.2); border-radius: 8px;
      padding: 7px; color: #fff; font-size: 12px; resize: none; outline: none; margin: 6px 0;
    }
    .mobile-sheet {
      position: fixed; inset: 0; background: rgba(3, 6, 14, 0.84);
      backdrop-filter: blur(10px); pointer-events: auto;
      display: flex; align-items: center; justify-content: center;
      padding: 16px; overflow: hidden; overscroll-behavior: contain;
    }
    .mobile-frame-wrap {
      display: flex; flex-direction: column; align-items: center; gap: 10px;
      max-height: 100%;
    }
    .mobile-frame {
      box-sizing: content-box;
      width: 390px;
      height: min(760px, calc(100vh - 110px));
      border-radius: 30px;
      border: 8px solid #1e293b;
      background: #030914;
      box-shadow: 0 28px 80px rgba(0, 0, 0, 0.85), 0 0 0 1px rgba(167, 139, 250, 0.25);
      overflow: hidden;
      display: flex;
      flex-direction: column;
    }
    .mobile-frame iframe { width: 390px; flex: 1; border: none; display: block; }
    .toast {
      position: fixed; top: 18px; left: 50%; transform: translateX(-50%);
      padding: 8px 16px; border-radius: 999px; background: rgba(9, 14, 28, 0.95);
      border: 1px solid rgba(52, 211, 153, 0.5); color: #a7f3d0;
      font-size: 12px; font-weight: 600; pointer-events: none;
      box-shadow: 0 12px 32px rgba(0, 0, 0, 0.5);
    }
    .toast.error {
      border-color: rgba(248, 113, 113, 0.65); color: #fecaca;
    }
    .note-head {
      display: flex; align-items: center; justify-content: space-between; gap: 8px;
    }
    .btn.danger { color: #fca5a5; }
    .btn.danger:hover { background: rgba(248, 113, 113, 0.14); color: #fecaca; }
    .collapsed-fab {
      position: fixed; bottom: 18px; right: 18px; pointer-events: auto;
      width: 42px; height: 42px; border-radius: 50%;
      background: rgba(9, 14, 28, 0.92); border: 1px solid rgba(167, 139, 250, 0.45);
      color: #fff; font-size: 16px; cursor: pointer;
      display: flex; align-items: center; justify-content: center;
      box-shadow: 0 10px 30px rgba(0, 0, 0, 0.55);
    }
  `;
  shadow.appendChild(style);

  const root = document.createElement('div');
  shadow.appendChild(root);

  let toastTimer = null;
  function showToast(msg, isError = false) {
    let t = shadow.querySelector('.toast');
    if (!t) {
      t = document.createElement('div');
      shadow.appendChild(t);
    }
    t.className = isError ? 'toast error' : 'toast';
    t.textContent = msg;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.remove(), isError ? 3600 : 2600);
  }

  function escapeHTML(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function selectorFor(el) {
    if (!el || el.nodeType !== 1) return 'body';
    if (el.id) return '#' + el.id;
    const tag = el.tagName.toLowerCase();
    const cls = typeof el.className === 'string'
      ? el.className.trim().split(/\s+/).filter(Boolean).slice(0, 2).join('.')
      : '';
    return cls ? `${tag}.${cls}` : tag;
  }

  function elementContextFor(el) {
    if (!el || el.nodeType !== 1) return '';
    const tag = el.tagName.toLowerCase();
    const rect = el.getBoundingClientRect ? el.getBoundingClientRect() : null;
    const dims = rect ? `${Math.round(rect.width)}x${Math.round(rect.height)}` : '';
    const rawText = (el.innerText || el.getAttribute?.('aria-label') || el.getAttribute?.('placeholder') || '').replace(/\s+/g, ' ').trim();
    const snippet = rawText ? ` "${rawText.slice(0, 42)}${rawText.length > 42 ? '…' : ''}"` : '';
    return `${tag}${snippet}${dims ? ' ' + dims : ''}`.trim();
  }

  function pinViewportPos(x, y) {
    return {
      left: x - (window.scrollX || 0),
      top: y - (window.scrollY || 0)
    };
  }

  function positionPopover(pop, pin) {
    const pos = pinViewportPos(pin.x, pin.y);
    pop.style.left = `${Math.min(window.innerWidth - 280, Math.max(12, pos.left + 12))}px`;
    pop.style.top = `${Math.min(window.innerHeight - 170, Math.max(12, pos.top + 12))}px`;
  }

  function updatePinPositions() {
    root.querySelectorAll('.pin[data-pin-x]').forEach((pin) => {
      const pos = pinViewportPos(Number(pin.dataset.pinX), Number(pin.dataset.pinY));
      pin.style.left = `${pos.left}px`;
      pin.style.top = `${pos.top}px`;
    });
    const pop = root.querySelector('.pin-popover');
    if (pop && state.pendingPin) {
      positionPopover(pop, state.pendingPin);
    }
  }

  window.addEventListener('scroll', updatePinPositions, { passive: true });
  window.addEventListener('resize', updatePinPositions, { passive: true });

  document.addEventListener('click', (e) => {
    if (!state.commentMode) return;
    if (e.composedPath().includes(host)) return;
    e.preventDefault();
    e.stopPropagation();
    state.pendingPin = {
      x: Math.round(e.clientX + (window.scrollX || 0)),
      y: Math.round(e.clientY + (window.scrollY || 0)),
      selector: selectorFor(e.target),
      context: elementContextFor(e.target)
    };
    render();
  }, true);

  let annotationsDigest = '[]';
  let syncingAnnotations = false;

  async function syncAnnotations() {
    if (syncingAnnotations) return;
    if (typeof document.hidden === 'boolean' && document.hidden) return;
    syncingAnnotations = true;
    try {
      const aRes = await fetch('/__gasper_design/annotations', { cache: 'no-store' });
      if (!aRes.ok) return;
      const next = await aRes.json();
      const digest = JSON.stringify(next);
      if (digest !== annotationsDigest) {
        if (state.pendingPin) {
          const activePop = root.querySelector('.pin-popover');
          const activeTA = activePop ? activePop.querySelector('textarea') : null;
          if (activeTA) state.pendingPin.draft = activeTA.value;
        }
        annotationsDigest = digest;
        state.annotations = next;
        render();
      }
    } catch {} finally {
      syncingAnnotations = false;
    }
  }

  window.addEventListener('focus', () => { void syncAnnotations(); });
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) void syncAnnotations();
  });
  setInterval(() => { void syncAnnotations(); }, 2000);

  async function loadAll() {
    try {
      const [sRes, tRes, aRes] = await Promise.all([
        fetch('/__gasper_design/state'),
        fetch('/__gasper_design/tokens'),
        fetch('/__gasper_design/annotations', { cache: 'no-store' })
      ]);
      if (sRes.ok) state.meta = await sRes.json();
      if (tRes.ok) state.tokens = await tRes.json();
      if (aRes.ok) {
        state.annotations = await aRes.json();
        annotationsDigest = JSON.stringify(state.annotations);
      }
    } catch {}
    render();
  }

  async function saveAnnotation(text) {
    if (!state.pendingPin || !text.trim()) return;
    const payload = {
      x: state.pendingPin.x,
      y: state.pendingPin.y,
      selector: state.pendingPin.selector,
      context: state.pendingPin.context || '',
      text: text.trim()
    };
    try {
      const res = await fetch('/__gasper_design/annotations', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      if (!res.ok) {
        let detail = `HTTP ${res.status}`;
        try {
          const errBody = await res.json();
          if (errBody && errBody.error) detail = errBody.error;
        } catch {}
        showToast(`Failed to save comment: ${detail}`, true);
        return;
      }
      state.annotations = await res.json();
      annotationsDigest = JSON.stringify(state.annotations);
      state.pendingPin = null;
      showToast('Comment saved to DESIGN_FEEDBACK.md');
    } catch {
      showToast('Failed to save comment: network error', true);
      return;
    }
    render();
  }

  async function deleteAnnotation(id) {
    const endpoint = id ? `/__gasper_design/annotations?id=${encodeURIComponent(id)}` : '/__gasper_design/annotations';
    try {
      const res = await fetch(endpoint, { method: 'DELETE' });
      if (!res.ok) {
        let detail = `HTTP ${res.status}`;
        try {
          const errBody = await res.json();
          if (errBody && errBody.error) detail = errBody.error;
        } catch {}
        showToast(`Failed to delete comment: ${detail}`, true);
        return;
      }
      state.annotations = await res.json();
      annotationsDigest = JSON.stringify(state.annotations);
      showToast(id ? 'Comment deleted' : 'All comments cleared');
    } catch {
      showToast('Failed to delete comment: network error', true);
      return;
    }
    render();
  }

  async function toggleResolved(id, resolved) {
    try {
      const res = await fetch('/__gasper_design/annotations', {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id, resolved })
      });
      if (!res.ok) {
        showToast('Failed to update status', true);
        return;
      }
      state.annotations = await res.json();
      annotationsDigest = JSON.stringify(state.annotations);
      showToast(resolved ? `Pin #${id} resolved` : `Pin #${id} reopened`);
    } catch {
      showToast('Failed to update status', true);
      return;
    }
    render();
  }

  const MOTION_PRESETS = {
    snappy: { preset: 'snappy', duration_fast: '120ms', duration_base: '200ms', duration_slow: '340ms', easing: 'cubic-bezier(0.2, 0.8, 0.2, 1)', reduced_motion: 'respect' },
    smooth: { preset: 'smooth', duration_fast: '160ms', duration_base: '280ms', duration_slow: '460ms', easing: 'cubic-bezier(0.22, 1, 0.36, 1)', reduced_motion: 'respect' },
    editorial: { preset: 'editorial', duration_fast: '200ms', duration_base: '360ms', duration_slow: '620ms', easing: 'cubic-bezier(0.16, 1, 0.3, 1)', reduced_motion: 'respect' },
    reduced: { preset: 'reduced', duration_fast: '0ms', duration_base: '0ms', duration_slow: '0ms', easing: 'linear', reduced_motion: 'instant' }
  };

  function applyLiveMotionVars(mt) {
    if (!mt) return;
    if (mt.duration_fast) document.documentElement.style.setProperty('--motion-duration-fast', mt.duration_fast);
    if (mt.duration_base) document.documentElement.style.setProperty('--motion-duration-base', mt.duration_base);
    if (mt.duration_slow) document.documentElement.style.setProperty('--motion-duration-slow', mt.duration_slow);
    if (mt.easing) document.documentElement.style.setProperty('--motion-ease', mt.easing);
  }

  async function saveTweakedTokens(colors, radius, motionTokens) {
    try {
      const payload = { colors, radius };
      if (motionTokens) payload.motion_tokens = motionTokens;
      const res = await fetch('/__gasper_design/tokens', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      if (!res.ok) {
        showToast('Failed to save tokens', true);
        return;
      }
      state.tokens = await res.json();
      showToast('Saved live tweaks to design-tokens.json');
    } catch {
      showToast('Failed to save tokens', true);
    }
    render();
  }

  async function approveDesign() {
    try {
      const res = await fetch('/__gasper_design/approve', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ variant: 'live', export: 'css' })
      });
      if (res.ok) {
        const data = await res.json();
        showToast(`Approved & exported (${(data.files || []).length} files)`);
      } else {
        showToast('Approve failed');
      }
    } catch {
      showToast('Approve failed');
    }
  }

  function extractPageCSSColors() {
    const found = {};
    try {
      const cs = getComputedStyle(document.documentElement);
      for (const sheet of Array.from(document.styleSheets)) {
        let rules;
        try { rules = sheet.cssRules; } catch { continue; }
        for (const rule of Array.from(rules || [])) {
          const text = rule.cssText || '';
          const matches = text.match(/--[a-zA-Z0-9_-]+\s*:\s*(#[0-9a-fA-F]{3,8}|rgba?\([^)]+\))/g);
          if (!matches) continue;
          for (const m of matches) {
            const [k, v] = m.split(':').map((s) => s.trim());
            if (k && v && !k.startsWith('--tw-')) {
              const resolved = cs.getPropertyValue(k).trim() || v;
              if (resolved.startsWith('#') || resolved.startsWith('rgb')) {
                found[k.replace(/^--/, '')] = resolved;
              }
            }
          }
        }
      }
    } catch {}
    return found;
  }

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && (state.drawer || state.pendingPin)) {
      state.drawer = null;
      state.pendingPin = null;
      render();
    }
  });

  function render() {
    root.innerHTML = '';

    // Render pinned visual comments anchored to document coordinates
    if (state.commentMode || state.drawer === 'comments') {
      state.annotations.forEach((a) => {
        const pin = document.createElement('div');
        pin.className = 'pin';
        pin.dataset.pinId = String(a.id);
        pin.dataset.pinX = String(a.x);
        pin.dataset.pinY = String(a.y);
        const pos = pinViewportPos(a.x, a.y);
        pin.style.left = `${pos.left}px`;
        pin.style.top = `${pos.top}px`;
        pin.textContent = a.resolved ? '✓' : String(a.id);
        if (a.resolved) {
          pin.style.background = 'linear-gradient(135deg, #10b981, #34d399)';
          pin.style.opacity = '0.55';
        }
        pin.title = `${a.selector}${a.context ? ' (' + a.context + ')' : ''}: ${a.text}`;
        pin.onclick = () => {
          state.drawer = 'comments';
          render();
        };
        root.appendChild(pin);
      });
    }

    // Pending pin composer
    if (state.pendingPin) {
      const pop = document.createElement('div');
      pop.className = 'pin-popover';
      positionPopover(pop, state.pendingPin);
      pop.innerHTML = `
        <div class="mono">${escapeHTML(state.pendingPin.selector)}</div>
        <textarea placeholder="Describe the change you want here..."></textarea>
        <div style="display:flex;justify-content:flex-end;gap:6px">
          <button class="btn" id="cancel-pin">Cancel</button>
          <button class="btn approve" id="save-pin">Save</button>
        </div>
      `;
      const ta = pop.querySelector('textarea');
      if (state.pendingPin.draft) ta.value = state.pendingPin.draft;
      ta.oninput = () => { if (state.pendingPin) state.pendingPin.draft = ta.value; };
      pop.querySelector('#cancel-pin').onclick = () => { state.pendingPin = null; render(); };
      pop.querySelector('#save-pin').onclick = () => saveAnnotation(ta.value);
      root.appendChild(pop);
      setTimeout(() => ta.focus(), 10);
    }

    // Single-viewport Mobile check sheet (on demand only, never by default!)
    if (state.drawer === 'mobile') {
      const sheet = document.createElement('div');
      sheet.className = 'mobile-sheet';
      sheet.onclick = () => { state.drawer = null; render(); };
      const wrap = document.createElement('div');
      wrap.className = 'mobile-frame-wrap';
      wrap.onclick = (e) => e.stopPropagation();
      const srcUrl = window.location.pathname + (window.location.search ? window.location.search + '&gd_nodock=1' : '?gd_nodock=1');
      wrap.innerHTML = `
        <div style="display:flex;align-items:center;gap:10px;color:#e2e8f0;font-size:12px">
          <span class="badge">Mobile · 390×812</span>
          <button class="btn active" id="close-mob">Close</button>
        </div>
        <div class="mobile-frame"><iframe src="${escapeHTML(srcUrl)}"></iframe></div>
      `;
      wrap.querySelector('#close-mob').onclick = () => { state.drawer = null; render(); };
      sheet.appendChild(wrap);
      root.appendChild(sheet);
    }

    if (state.collapsed) {
      const fab = document.createElement('button');
      fab.className = 'collapsed-fab';
      fab.title = 'Open Gasper-Design Dock';
      fab.textContent = '🐾';
      fab.onclick = () => { state.collapsed = false; render(); };
      root.appendChild(fab);
      return;
    }

    const wrap = document.createElement('div');
    wrap.className = 'dock-wrap';

    // Optional drawer above dock
    if (state.drawer === 'tokens') {
      const d = document.createElement('div');
      d.className = 'drawer';
      const liveColors = extractPageCSSColors();
      const colors = Object.keys(liveColors).length > 0 ? liveColors : ((state.tokens && state.tokens.colors) || {});
      const fonts = (state.tokens && state.tokens.fonts) || {};
      const swatches = Object.entries(colors).slice(0, 14).map(([k, v]) => `
        <div class="swatch" data-hex="${escapeHTML(v)}" title="Click to copy ${escapeHTML(v)}" style="cursor:pointer">
          <span class="swatch-box" style="background:${escapeHTML(v)}"></span>
          <div style="min-width:0;overflow:hidden"><div style="font-weight:600;color:#fff;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${escapeHTML(k)}</div><div class="mono">${escapeHTML(v)}</div></div>
        </div>
      `).join('');
      const fontLine = (fonts.display || fonts.body)
        ? `<div class="mono" style="margin-top:10px;padding-top:8px;border-top:1px solid rgba(148,163,184,0.14)">Fonts: ${escapeHTML(fonts.display || '—')} · ${escapeHTML(fonts.body || '—')} · ${escapeHTML(fonts.mono || '—')}</div>`
        : '';
      const tokColors = (state.tokens && state.tokens.colors) || {};
      const tweakKeys = ['background', 'surface', 'primary', 'accent'];
      const tweakRows = tweakKeys.map((k) => {
        const val = tokColors[k] || colors[k] || '#38bdf8';
        const hex = /^#[0-9a-fA-F]{6}$/.test(val) ? val : '#38bdf8';
        return `<label style="display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:11px;margin-top:6px">
          <span class="mono">--${k}</span>
          <input type="color" class="tweak-color" data-key="${k}" value="${escapeHTML(hex)}" style="width:36px;height:22px;border:none;background:transparent;cursor:pointer" />
        </label>`;
      }).join('');
      const curRadius = (state.tokens && state.tokens.radius) || '0.75rem';
      const curMotion = (state.tokens && state.tokens.motion_tokens) || MOTION_PRESETS.snappy;
      const curMotionPreset = curMotion.preset || 'snappy';
      const motionOptions = ['snappy', 'smooth', 'editorial', 'reduced'].map((name) =>
        `<option value="${name}" ${curMotionPreset === name ? 'selected' : ''}>${name}</option>`
      ).join('');
      d.innerHTML = `
        <div class="drawer-head">
          <span>Design Tokens (${Object.keys(colors).length})</span>
          <button class="btn" id="close-d">✕</button>
        </div>
        <div class="swatch-grid">${swatches || '<div class="mono">No color tokens detected yet.</div>'}</div>
        ${fontLine}
        <div style="margin-top:10px;padding-top:8px;border-top:1px solid rgba(148,163,184,0.14)">
          <div style="display:flex;align-items:center;justify-content:space-between;font-weight:700;font-size:11.5px;margin-bottom:4px">
            <span>Live CSS Tweaker</span>
            <button class="btn approve" id="save-tweaks" style="padding:3px 9px;font-size:11px">Save Tokens</button>
          </div>
          ${tweakRows}
          <label style="display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:11px;margin-top:6px">
            <span class="mono">--radius</span>
            <input type="text" id="tweak-radius" value="${escapeHTML(curRadius)}" style="width:86px;padding:2px 6px;border-radius:6px;background:rgba(255,255,255,0.06);border:1px solid rgba(148,163,184,0.25);color:#fff;font-size:11px" />
          </label>
          <label style="display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:11px;margin-top:6px">
            <span class="mono">--motion</span>
            <select id="tweak-motion-preset" style="width:110px;padding:2px 6px;border-radius:6px;background:#0f172a;border:1px solid rgba(148,163,184,0.25);color:#fff;font-size:11px">${motionOptions}</select>
          </label>
          <div class="mono" id="motion-preview-meta" style="margin-top:4px;font-size:10px;opacity:0.85">${escapeHTML(curMotion.duration_fast || '120ms')} / ${escapeHTML(curMotion.duration_base || '200ms')} / ${escapeHTML(curMotion.duration_slow || '340ms')} · ${escapeHTML(curMotion.easing || '')}</div>
        </div>
      `;
      d.querySelector('#close-d').onclick = () => { state.drawer = null; render(); };
      d.querySelectorAll('.swatch[data-hex]').forEach((el) => {
        el.onclick = () => {
          navigator.clipboard?.writeText(el.dataset.hex);
          showToast(`Copied ${el.dataset.hex}`);
        };
      });
      const pendingTweaks = { ...tokColors };
      let pendingMotion = { ...curMotion };
      d.querySelectorAll('.tweak-color').forEach((inp) => {
        inp.oninput = () => {
          const k = inp.dataset.key;
          pendingTweaks[k] = inp.value;
          document.documentElement.style.setProperty(`--${k}`, inp.value);
          document.documentElement.style.setProperty(`--color-${k}`, inp.value);
        };
      });
      const radInput = d.querySelector('#tweak-radius');
      if (radInput) {
        radInput.oninput = () => {
          document.documentElement.style.setProperty('--radius', radInput.value);
        };
      }
      const motionSel = d.querySelector('#tweak-motion-preset');
      const motionMeta = d.querySelector('#motion-preview-meta');
      if (motionSel) {
        motionSel.onchange = () => {
          const preset = MOTION_PRESETS[motionSel.value] || MOTION_PRESETS.snappy;
          pendingMotion = { ...preset };
          applyLiveMotionVars(pendingMotion);
          if (motionMeta) {
            motionMeta.textContent = `${pendingMotion.duration_fast} / ${pendingMotion.duration_base} / ${pendingMotion.duration_slow} · ${pendingMotion.easing}`;
          }
        };
      }
      const saveBtn = d.querySelector('#save-tweaks');
      if (saveBtn) {
        saveBtn.onclick = () => saveTweakedTokens(pendingTweaks, radInput ? radInput.value.trim() : curRadius, pendingMotion);
      }
      wrap.appendChild(d);
    } else if (state.drawer === 'comments') {
      const d = document.createElement('div');
      d.className = 'drawer';
      const openCount = state.annotations.filter((a) => !a.resolved).length;
      const list = state.annotations.length === 0
        ? '<div class="mono">Click "Pin" in the dock and click anywhere on the page to leave visual feedback for your AI agent.</div>'
        : state.annotations.map((a) => `
            <div class="note-item" data-note-id="${a.id}" style="${a.resolved ? 'opacity:0.55' : ''}">
              <div class="note-head">
                <div class="mono">#${a.id} · ${escapeHTML(a.selector)}${a.resolved ? ' · ✓ resolved' : ''}</div>
                <div style="display:flex;gap:4px">
                  <button class="btn toggle-note" data-toggle-id="${a.id}" data-next="${a.resolved ? '0' : '1'}" title="${a.resolved ? 'Reopen pin' : 'Mark resolved'}">${a.resolved ? '↺' : '✓'}</button>
                  <button class="btn danger del-note" data-del-id="${a.id}" title="Delete comment">Delete</button>
                </div>
              </div>
              ${a.context ? `<div class="mono" style="font-size:10px;opacity:0.8;margin-top:2px">${escapeHTML(a.context)}</div>` : ''}
              <div style="margin-top:3px;${a.resolved ? 'text-decoration:line-through' : ''}">${escapeHTML(a.text)}</div>
            </div>
          `).join('');
      d.innerHTML = `
        <div class="drawer-head">
          <span>Visual Feedback (${openCount} open / ${state.annotations.length})</span>
          <div style="display:flex;gap:6px">
            ${state.annotations.length > 0 ? '<button class="btn danger" id="clear-fb">Clear</button>' : ''}
            <button class="btn active" id="copy-fb">📋 Copy Prompt</button>
            <button class="btn" id="close-d">✕</button>
          </div>
        </div>
        ${list}
      `;
      d.querySelector('#close-d').onclick = () => { state.drawer = null; render(); };
      const clearBtn = d.querySelector('#clear-fb');
      if (clearBtn) {
        clearBtn.onclick = () => deleteAnnotation(null);
      }
      d.querySelectorAll('.toggle-note').forEach((btn) => {
        btn.onclick = () => toggleResolved(Number(btn.dataset.toggleId), btn.dataset.next === '1');
      });
      d.querySelectorAll('.del-note').forEach((btn) => {
        btn.onclick = () => deleteAnnotation(Number(btn.dataset.delId));
      });
      d.querySelector('#copy-fb').onclick = () => {
        const openPins = state.annotations.filter((a) => !a.resolved);
        const items = openPins.length > 0 ? openPins : state.annotations;
        const header = `Apply the following Gasper-Design feedback on route ${window.location.pathname} (from DESIGN_FEEDBACK.md):`;
        const body = items.map((a) => `${a.id}. [${a.selector}]${a.context ? ' (' + a.context + ')' : ''} — ${a.text}`).join('\n');
        navigator.clipboard?.writeText(`${header}\n${body}`);
        showToast(`Copied ${items.length} pin(s) as agent prompt`);
      };
      wrap.appendChild(d);
    }

    const dock = document.createElement('div');
    dock.className = 'dock';
    dock.innerHTML = `
      <span class="brand" id="collapse-dock" title="Minimize dock">
        <span class="dot"></span>
        <span>Gasper-Design</span>
      </span>
      <button class="btn ${state.commentMode ? 'active' : ''}" id="btn-pin" title="Click anywhere on page to drop a feedback pin">
        Pin ${state.annotations.length ? `<span class="badge">${state.annotations.length}</span>` : ''}
      </button>
      <button class="btn ${state.drawer === 'comments' ? 'active' : ''}" id="btn-notes">Notes</button>
      <button class="btn ${state.drawer === 'tokens' ? 'active' : ''}" id="btn-tokens">Tokens</button>
      <button class="btn ${state.drawer === 'mobile' ? 'active' : ''}" id="btn-mobile">Mobile 390</button>
      <button class="btn approve" id="btn-approve">✓ Approve &amp; Export</button>
    `;
    dock.querySelector('#collapse-dock').onclick = () => { state.collapsed = true; state.drawer = null; render(); };
    dock.querySelector('#btn-pin').onclick = () => {
      state.commentMode = !state.commentMode;
      showToast(state.commentMode ? 'Pin mode ON — click any element' : 'Pin mode OFF');
      render();
      if (state.commentMode) void syncAnnotations();
    };
    dock.querySelector('#btn-notes').onclick = () => {
      state.drawer = state.drawer === 'comments' ? null : 'comments';
      render();
      if (state.drawer === 'comments') void syncAnnotations();
    };
    dock.querySelector('#btn-tokens').onclick = () => { state.drawer = state.drawer === 'tokens' ? null : 'tokens'; render(); };
    dock.querySelector('#btn-mobile').onclick = () => { state.drawer = state.drawer === 'mobile' ? null : 'mobile'; render(); };
    dock.querySelector('#btn-approve').onclick = approveDesign;

    wrap.appendChild(dock);
    root.appendChild(wrap);
  }

  loadAll();
})();
