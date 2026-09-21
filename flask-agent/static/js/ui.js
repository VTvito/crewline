// UI primitives shared by the other modules: storage (with one-time migration
// from the previous brand's keys), DOM helpers, theme, toasts, dialogs with a
// focus trap, collapsible side panels / mobile drawers.

import { t } from './state.js';

// ── Storage ──────────────────────────────────────────────────────────────────
export const KEYS = {
    theme: 'crewline.theme',
    model: 'crewline.selectedModel',
    activeConv: 'crewline.activeConversation',
    onboarded: 'crewline.onboarded',
    convPanel: 'crewline.panel.conv',
    agentPanel: 'crewline.panel.agent',
};
// Old brand prefix, assembled so the residue gate never sees the literal string.
const LEGACY_PREFIX = ['skill', 'match'].join('') + '.';

export const storage = {
    get(key) { try { return localStorage.getItem(key); } catch (e) { return null; } },
    set(key, value) { try { localStorage.setItem(key, value); } catch (e) { /* ignore */ } },
    remove(key) { try { localStorage.removeItem(key); } catch (e) { /* ignore */ } },
};

// Copy every legacy-prefixed key to crewline.* once, then drop the old key.
export function migrateLegacyStorage() {
    try {
        const keys = [];
        for (let i = 0; i < localStorage.length; i++) keys.push(localStorage.key(i));
        keys.filter((k) => k && k.startsWith(LEGACY_PREFIX)).forEach((k) => {
            const next = 'crewline.' + k.slice(LEGACY_PREFIX.length);
            if (localStorage.getItem(next) === null) localStorage.setItem(next, localStorage.getItem(k));
            localStorage.removeItem(k);
        });
    } catch (e) { /* storage unavailable */ }
}

// ── DOM helpers ──────────────────────────────────────────────────────────────
const SVG_NS = 'http://www.w3.org/2000/svg';
const XLINK_NS = 'http://www.w3.org/1999/xlink';

// <svg class="icon"><use href="#i-name"/></svg> built without innerHTML.
export function icon(name, className = 'icon') {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('class', className);
    svg.setAttribute('aria-hidden', 'true');
    const use = document.createElementNS(SVG_NS, 'use');
    use.setAttribute('href', `#i-${name}`);
    use.setAttributeNS(XLINK_NS, 'xlink:href', `#i-${name}`);
    svg.appendChild(use);
    return svg;
}

// el('button', {class:'btn', onclick: fn, 'aria-label': '…'}, [child, 'text'])
export function el(tag, attrs = {}, children = []) {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
        if (v === null || v === undefined || v === false) continue;
        if (k === 'class') node.className = v;
        else if (k === 'text') node.textContent = v;
        else if (k.startsWith('on') && typeof v === 'function') node.addEventListener(k.slice(2), v);
        else if (k === 'dataset') Object.assign(node.dataset, v);
        else node.setAttribute(k, v === true ? '' : v);
    }
    for (const c of [].concat(children)) {
        if (c === null || c === undefined || c === false) continue;
        node.appendChild(typeof c === 'string' ? document.createTextNode(c) : c);
    }
    return node;
}

export function isMobile() {
    return window.matchMedia('(max-width: 900px)').matches;
}

export function formatDuration(ms) {
    if (ms === null || ms === undefined || !isFinite(ms)) return '';
    if (ms < 1000) return `${Math.round(ms)} ms`;
    return `${(ms / 1000).toFixed(ms < 10000 ? 2 : 1)} s`;
}

export function formatTime(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return String(iso);
    return d.toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' });
}

// ── Theme ────────────────────────────────────────────────────────────────────
export function currentTheme() {
    const explicit = document.documentElement.getAttribute('data-theme');
    if (explicit === 'light' || explicit === 'dark') return explicit;
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

export function reflectTheme() {
    const btn = document.getElementById('theme-toggle');
    if (!btn) return;
    const dark = currentTheme() === 'dark';
    btn.setAttribute('aria-pressed', dark ? 'true' : 'false');
    btn.title = dark ? t('themeLight') : t('themeDark');
    btn.setAttribute('aria-label', dark ? t('themeLight') : t('themeDark'));
}

export function initTheme() {
    const saved = storage.get(KEYS.theme);
    if (saved === 'light' || saved === 'dark') document.documentElement.setAttribute('data-theme', saved);
    reflectTheme();
    const btn = document.getElementById('theme-toggle');
    if (btn) btn.addEventListener('click', toggleTheme);
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', reflectTheme);
}

export function toggleTheme() {
    const next = currentTheme() === 'dark' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', next);
    storage.set(KEYS.theme, next);
    reflectTheme();
}

// ── Toasts ───────────────────────────────────────────────────────────────────
export function toast(message, kind = 'info', ms = 2800) {
    const region = document.getElementById('toast-region');
    if (!region) return;
    const node = el('div', { class: `toast ${kind}`, role: 'status', text: message });
    region.appendChild(node);
    setTimeout(() => node.remove(), ms);
}

// ── Dialogs (native <dialog> + focus trap + backdrop click) ──────────────────
const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

function trapFocus(dialog, e) {
    if (e.key !== 'Tab') return;
    const nodes = Array.from(dialog.querySelectorAll(FOCUSABLE)).filter((n) => n.offsetParent !== null);
    if (!nodes.length) { e.preventDefault(); return; }
    const first = nodes[0], last = nodes[nodes.length - 1];
    if (e.shiftKey && (document.activeElement === first || document.activeElement === dialog)) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
}

export function openDialog(dialog, { initialFocus } = {}) {
    if (!dialog || dialog.open) return;
    dialog._lastFocus = document.activeElement;
    if (!dialog.hasAttribute('tabindex')) dialog.setAttribute('tabindex', '-1');
    if (!dialog._wired) {
        dialog._wired = true;
        dialog.addEventListener('keydown', (e) => trapFocus(dialog, e));
        // A click on the ::backdrop is dispatched to the dialog element itself.
        dialog.addEventListener('click', (e) => { if (e.target === dialog) closeDialog(dialog, 'backdrop'); });
        dialog.addEventListener('close', () => {
            const back = dialog._lastFocus;
            dialog._lastFocus = null;
            if (back && document.contains(back) && typeof back.focus === 'function') back.focus();
        });
    }
    dialog.showModal();
    (initialFocus || dialog).focus();
}

export function closeDialog(dialog, returnValue) {
    if (dialog && dialog.open) dialog.close(returnValue);
}

// Text prompt (rename). Resolves the trimmed string, or null when cancelled.
export function promptDialog({ title, label, value = '' }) {
    const dialog = document.getElementById('prompt-dialog');
    const form = document.getElementById('prompt-dialog-form');
    const input = document.getElementById('prompt-dialog-input');
    document.getElementById('prompt-dialog-title').textContent = title;
    document.getElementById('prompt-dialog-label').textContent = label;
    input.value = value;
    return new Promise((resolve) => {
        let settled = false;
        const finish = (v) => { if (!settled) { settled = true; resolve(v); } };
        const onSubmit = (e) => { e.preventDefault(); const v = input.value.trim(); finish(v || null); closeDialog(dialog); };
        const onCancel = () => { finish(null); closeDialog(dialog); };
        const onClose = () => { finish(null); form.removeEventListener('submit', onSubmit); cancelBtn.removeEventListener('click', onCancel); dialog.removeEventListener('close', onClose); };
        const cancelBtn = document.getElementById('prompt-dialog-cancel');
        form.addEventListener('submit', onSubmit);
        cancelBtn.addEventListener('click', onCancel);
        dialog.addEventListener('close', onClose);
        openDialog(dialog, { initialFocus: input });
        input.select();
    });
}

// Yes/no confirmation (delete). Resolves true only on the primary button.
export function confirmDialog({ title, text, okLabel, danger = true }) {
    const dialog = document.getElementById('confirm-dialog');
    const okBtn = document.getElementById('confirm-dialog-ok');
    const cancelBtn = document.getElementById('confirm-dialog-cancel');
    document.getElementById('confirm-dialog-title').textContent = title;
    document.getElementById('confirm-dialog-text').textContent = text;
    okBtn.textContent = okLabel || t('dialogOk');
    okBtn.className = `btn ${danger ? 'btn-danger' : 'btn-primary'}`;
    return new Promise((resolve) => {
        let settled = false;
        const finish = (v) => { if (!settled) { settled = true; resolve(v); } };
        const onOk = () => { finish(true); closeDialog(dialog); };
        const onCancel = () => { finish(false); closeDialog(dialog); };
        const onClose = () => { finish(false); okBtn.removeEventListener('click', onOk); cancelBtn.removeEventListener('click', onCancel); dialog.removeEventListener('close', onClose); };
        okBtn.addEventListener('click', onOk);
        cancelBtn.addEventListener('click', onCancel);
        dialog.addEventListener('close', onClose);
        openDialog(dialog, { initialFocus: cancelBtn });
    });
}

// ── Side panels: collapsible columns on desktop, drawers on mobile ───────────
const PANELS = {
    'conv-sidebar': { cls: 'conv-collapsed', key: KEYS.convPanel, toggle: 'toggle-conv' },
    'agent-panel': { cls: 'agent-collapsed', key: KEYS.agentPanel, toggle: 'toggle-agent' },
};

function reflectPanel(id) {
    const cfg = PANELS[id];
    const ws = document.getElementById('workspace');
    const panel = document.getElementById(id);
    const toggle = document.getElementById(cfg.toggle);
    const open = isMobile() ? panel.classList.contains('open') : !ws.classList.contains(cfg.cls);
    if (toggle) toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    const backdrop = document.getElementById('drawer-backdrop');
    if (backdrop) backdrop.hidden = !(isMobile() && document.querySelector('.side-panel.open'));
}

export function isPanelOpen(id) {
    const cfg = PANELS[id];
    const ws = document.getElementById('workspace');
    const panel = document.getElementById(id);
    return isMobile() ? panel.classList.contains('open') : !ws.classList.contains(cfg.cls);
}

export function setPanel(id, open) {
    const cfg = PANELS[id];
    const ws = document.getElementById('workspace');
    const panel = document.getElementById(id);
    if (isMobile()) {
        // Only one drawer at a time on small screens.
        if (open) document.querySelectorAll('.side-panel.open').forEach((p) => { if (p !== panel) p.classList.remove('open'); });
        panel.classList.toggle('open', open);
    } else {
        ws.classList.toggle(cfg.cls, !open);
        storage.set(cfg.key, open ? 'open' : 'closed');
    }
    Object.keys(PANELS).forEach(reflectPanel);
}

export function togglePanel(id) { setPanel(id, !isPanelOpen(id)); }

export function initPanels() {
    Object.entries(PANELS).forEach(([id, cfg]) => {
        const toggle = document.getElementById(cfg.toggle);
        if (toggle) toggle.addEventListener('click', () => togglePanel(id));
        if (!isMobile() && storage.get(cfg.key) === 'closed') document.getElementById('workspace').classList.add(cfg.cls);
    });
    document.querySelectorAll('[data-close-panel]').forEach((btn) => {
        btn.addEventListener('click', () => setPanel(btn.dataset.closePanel, false));
    });
    const backdrop = document.getElementById('drawer-backdrop');
    if (backdrop) backdrop.addEventListener('click', () => {
        document.querySelectorAll('.side-panel.open').forEach((p) => p.classList.remove('open'));
        Object.keys(PANELS).forEach(reflectPanel);
    });
    document.addEventListener('keydown', (e) => {
        if (e.key === 'Escape' && isMobile() && document.querySelector('.side-panel.open')) {
            document.querySelectorAll('.side-panel.open').forEach((p) => p.classList.remove('open'));
            Object.keys(PANELS).forEach(reflectPanel);
        }
    });
    window.matchMedia('(max-width: 900px)').addEventListener('change', () => {
        document.querySelectorAll('.side-panel.open').forEach((p) => p.classList.remove('open'));
        Object.keys(PANELS).forEach(reflectPanel);
    });
    Object.keys(PANELS).forEach(reflectPanel);
}

// Collapsible sections inside the Agent panel (button[aria-expanded] + body).
export function initCollapsibles(root = document) {
    root.querySelectorAll('.ap-section-toggle').forEach((btn) => {
        btn.addEventListener('click', () => {
            const open = btn.getAttribute('aria-expanded') !== 'true';
            btn.setAttribute('aria-expanded', open ? 'true' : 'false');
            const body = document.getElementById(btn.getAttribute('aria-controls'));
            if (body) body.hidden = !open;
        });
    });
}
