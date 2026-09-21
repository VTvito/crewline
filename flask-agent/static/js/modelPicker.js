// Model picker: a custom combobox (toggle button + panel with search, Free/Paid
// filters, a live-filtered listbox with arrow-key navigation) plus the
// availability semaphore for free OpenRouter models.

import { api } from './api.js';
import { state, t, emit } from './state.js';
import { el, storage, KEYS } from './ui.js';

const comboToggle  = document.getElementById('combo-toggle');
const comboCurrent = document.getElementById('combo-current');
const comboPanel   = document.getElementById('combo-panel');
const comboSearch  = document.getElementById('combo-search');
const comboList    = document.getElementById('combo-list');
const comboFilters = document.getElementById('combo-filters');
const comboWrap    = document.getElementById('model-combo');
const comboLegend  = document.getElementById('combo-legend');

let allModels = [];        // full catalog from /models
let activeFilter = 'all';  // 'all' | 'free' | 'paid'
let focusedIndex = -1;     // keyboard cursor in the rendered list
let rendered = [];         // models currently rendered (filtered)

// ── Availability semaphore ───────────────────────────────────────────────────
// Free OpenRouter models are often overloaded; a colored dot next to each free
// model shows live availability (green/amber/red). Health is fetched lazily for
// the free models that actually scroll into view, and cached client-side.
let modelHealth = {};              // id -> {state, uptime, latency, reason}
let providerIsOpenRouter = false;  // semaphore only applies to OpenRouter
const healthPending = new Set();   // free ids seen but not yet requested
let healthTimer = null;            // debounce handle for batched requests

export function isFree(m) {
    return parseFloat(m.prompt_price) === 0 && parseFloat(m.completion_price) === 0;
}

// Per-million-tokens price from OpenRouter's per-token string.
function fmtPrice(perToken) {
    const n = parseFloat(perToken);
    if (!isFinite(n) || n <= 0) return null;
    return `$${(n * 1e6).toFixed(2)}`;
}

function metaText(m) {
    const parts = [];
    if (m.context_length) parts.push(`${Math.round(m.context_length / 1000)}k ctx`);
    if (!isFree(m)) {
        const pin = fmtPrice(m.prompt_price), pout = fmtPrice(m.completion_price);
        if (pin && pout) parts.push(`${pin} / ${pout} per Mtok`);
    }
    return parts.join(' · ');
}

export function getCurrentModel() { return state.model; }

// Price info for the selected model (used by the metrics section as a fallback
// cost estimate when the backend does not send cost_usd).
export function getModelPricing(id) {
    const m = allModels.find((x) => x.id === id);
    if (!m) return null;
    const pin = parseFloat(m.prompt_price), pout = parseFloat(m.completion_price);
    if (!isFinite(pin) || !isFinite(pout)) return null;
    return { prompt: pin, completion: pout };
}

function setCurrent(id) {
    state.model = id || '';
    if (comboCurrent) comboCurrent.textContent = id || t('modelDefault');
    if (id) storage.set(KEYS.model, id);
    updateToggleDot();
    emit('model:changed', state.model);
}

function healthTooltip(h) {
    if (!h) return t('healthUnknown');
    const label = { ok: t('healthOk'), degraded: t('healthDegraded'), down: t('healthDown') }[h.state] || t('healthUnknown');
    return (h.uptime != null) ? `${label} · ${t('healthUptime', { uptime: h.uptime })}` : label;
}

function makeStatusDot(id, paid) {
    const dot = el('span', { class: 'ci-status', 'data-health-id': id });
    if (paid) {
        dot.classList.add('s-ok');
        dot.title = t('healthPaid');
    } else {
        const h = modelHealth[id];
        dot.classList.add('s-' + (h ? h.state : 'unknown'));
        dot.title = h ? healthTooltip(h) : t('healthUnknown');
    }
    return dot;
}

function applyHealth(map) {
    Object.assign(modelHealth, map);
    Object.keys(map).forEach((id) => {
        const h = map[id];
        document.querySelectorAll(`[data-health-id="${CSS.escape(id)}"]`).forEach((dot) => {
            dot.className = 'ci-status s-' + (h.state || 'unknown');
            dot.title = healthTooltip(h);
        });
    });
    updateToggleDot();
}

async function requestHealth(ids) {
    if (!providerIsOpenRouter || !ids || !ids.length) return;
    try {
        const r = await api.modelHealth(ids);
        if (r.ok) applyHealth(r.data);
    } catch (e) { /* dots simply stay 'unknown' */ }
}

const healthObserver = ('IntersectionObserver' in window) ? new IntersectionObserver((entries) => {
    entries.forEach((e) => {
        if (!e.isIntersecting) return;
        const id = e.target.getAttribute('data-model-id');
        healthObserver.unobserve(e.target);
        if (id && providerIsOpenRouter && !modelHealth[id]) healthPending.add(id);
    });
    if (healthPending.size) {
        clearTimeout(healthTimer);
        healthTimer = setTimeout(() => {
            const ids = [...healthPending];
            healthPending.clear();
            requestHealth(ids);
        }, 150);
    }
}, { root: comboList, threshold: 0.1 }) : null;

// Reflect the selected free model's availability on the closed toggle button.
function updateToggleDot() {
    if (!comboToggle) return;
    let dot = document.getElementById('toggle-status');
    const m = allModels.find((x) => x.id === state.model);
    if (!m || !isFree(m) || !providerIsOpenRouter) {
        if (dot) dot.remove();
        return;
    }
    if (!dot) {
        dot = el('span', { id: 'toggle-status' });
        comboToggle.insertBefore(dot, comboToggle.firstChild);
    }
    const h = modelHealth[state.model];
    dot.className = 'ci-status s-' + (h ? h.state : 'unknown');
    dot.title = h ? healthTooltip(h) : t('healthUnknown');
    if (!h) requestHealth([state.model]);
}

function filteredModels() {
    const q = comboSearch ? comboSearch.value.trim().toLowerCase() : '';
    return allModels.filter((m) => {
        if (activeFilter === 'free' && !isFree(m)) return false;
        if (activeFilter === 'paid' && isFree(m)) return false;
        if (q && !(m.id.toLowerCase().includes(q) || (m.name && m.name.toLowerCase().includes(q)))) return false;
        return true;
    });
}

function setFocused(index) {
    const items = comboList.querySelectorAll('.combo-item');
    if (!items.length) { focusedIndex = -1; comboSearch.removeAttribute('aria-activedescendant'); return; }
    focusedIndex = Math.max(0, Math.min(index, items.length - 1));
    items.forEach((li, i) => li.classList.toggle('focused', i === focusedIndex));
    const li = items[focusedIndex];
    comboSearch.setAttribute('aria-activedescendant', li.id);
    li.scrollIntoView({ block: 'nearest' });
}

function renderList() {
    if (!comboList) return;
    rendered = filteredModels();
    comboList.replaceChildren();
    focusedIndex = -1;
    comboSearch.removeAttribute('aria-activedescendant');
    if (!rendered.length) {
        comboList.appendChild(el('li', { class: 'combo-empty', text: t('noModelsMatch') }));
        return;
    }
    rendered.forEach((m, i) => {
        const free = isFree(m);
        const li = el('li', {
            class: 'combo-item' + (m.id === state.model ? ' selected' : ''),
            role: 'option', id: `combo-opt-${i}`,
            'aria-selected': m.id === state.model ? 'true' : 'false',
            'data-model-id': m.id,
        });
        li.appendChild(makeStatusDot(m.id, !free));
        const meta = el('div', { class: 'ci-meta' });
        if (free) {
            meta.appendChild(el('span', { class: 'ci-free', text: 'FREE' }));
            const rest = metaText(m);
            if (rest) meta.appendChild(document.createTextNode(' · ' + rest));
        } else {
            meta.textContent = metaText(m);
        }
        li.appendChild(el('div', { class: 'ci-body' }, [el('div', { class: 'ci-id', text: m.id }), meta]));
        li.addEventListener('click', () => { setCurrent(m.id); closePanel(); comboToggle.focus(); });
        li.addEventListener('mousemove', () => { if (focusedIndex !== i) setFocused(i); });
        comboList.appendChild(li);
        if (free && healthObserver && providerIsOpenRouter && !modelHealth[m.id]) healthObserver.observe(li);
    });
    const selectedIdx = rendered.findIndex((m) => m.id === state.model);
    if (selectedIdx >= 0) setFocused(selectedIdx);
}

function openPanel() {
    if (!comboPanel) return;
    comboPanel.hidden = false;
    comboToggle.setAttribute('aria-expanded', 'true');
    if (comboSearch) comboSearch.value = '';
    renderList();
    if (comboSearch) comboSearch.focus();
}
function closePanel() {
    if (!comboPanel) return;
    comboPanel.hidden = true;
    comboToggle.setAttribute('aria-expanded', 'false');
}
function togglePanel() { comboPanel.hidden ? openPanel() : closePanel(); }

// Load the catalog from the backend and prime the picker.
export async function loadModels() {
    if (!comboToggle) return;
    try {
        const r = await api.getModels();
        if (!r.ok) throw new Error(`HTTP ${r.status}`);
        const data = r.data;
        allModels = Array.isArray(data.models) ? data.models : [];
        providerIsOpenRouter = (data.provider === 'openrouter');
        state.provider = data.provider || '';
        if (comboLegend) comboLegend.hidden = !providerIsOpenRouter;
        const ids = new Set(allModels.map((m) => m.id));
        const saved = storage.get(KEYS.model);
        setCurrent((saved && ids.has(saved)) ? saved : (data.default || (allModels[0] && allModels[0].id) || ''));
        const count = data.count || allModels.length;
        if (comboSearch) comboSearch.placeholder = t('comboSearchCount', { count });
        comboToggle.title = t('modelsCountTitle', { count, provider: data.provider || 'unknown' }) + (data.live ? t('liveCatalogSuffix') : '');
    } catch (error) {
        console.warn('Failed to load models:', error);
        if (comboCurrent) comboCurrent.textContent = t('modelDefault');
    }
}

export function initModelPicker() {
    if (!comboToggle) return;
    comboToggle.addEventListener('click', (e) => { e.stopPropagation(); togglePanel(); });
    comboToggle.addEventListener('keydown', (e) => {
        if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); openPanel(); }
    });
    comboSearch.addEventListener('input', renderList);
    comboSearch.addEventListener('keydown', (e) => {
        switch (e.key) {
            case 'Escape': e.preventDefault(); closePanel(); comboToggle.focus(); break;
            case 'ArrowDown': e.preventDefault(); setFocused(focusedIndex + 1); break;
            case 'ArrowUp': e.preventDefault(); setFocused(focusedIndex - 1); break;
            case 'Home': e.preventDefault(); setFocused(0); break;
            case 'End': e.preventDefault(); setFocused(rendered.length - 1); break;
            case 'Enter':
                e.preventDefault();
                if (focusedIndex >= 0 && rendered[focusedIndex]) { setCurrent(rendered[focusedIndex].id); closePanel(); comboToggle.focus(); }
                break;
            case 'Tab': closePanel(); break;
            default: break;
        }
    });
    comboFilters.addEventListener('click', (e) => {
        const btn = e.target.closest('.combo-filter');
        if (!btn) return;
        activeFilter = btn.dataset.filter;
        comboFilters.querySelectorAll('.combo-filter').forEach((b) => {
            const on = b === btn;
            b.classList.toggle('active', on);
            b.setAttribute('aria-pressed', on ? 'true' : 'false');
        });
        renderList();
        comboSearch.focus();
    });
    // Close when clicking outside the picker.
    document.addEventListener('click', (e) => {
        if (comboPanel && !comboPanel.hidden && comboWrap && !comboWrap.contains(e.target)) closePanel();
    });
    loadModels();
}
