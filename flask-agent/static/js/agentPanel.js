// Agent panel: makes the agent's work visible.
//   1. Timeline  — one entry per tool_call/tool_result (live SSE or replayed trace)
//   2. Pending   — the human-in-the-loop card built from a `confirmation` event
//   3. Context   — GET /mcp/context (projects, last engagements, last search results)
//   4. Metrics   — from `usage` events
//   5. Audit     — GET /audit (confirmed/cancelled writes)

import { api } from './api.js';
import { state, t } from './state.js';
import { el, icon, formatDuration, formatTime, toast, setPanel, isMobile } from './ui.js';
import { getModelPricing } from './modelPicker.js';

const timelineEl   = document.getElementById('timeline');
const timelineEmpty = document.getElementById('timeline-empty');
const timelineBadge = document.getElementById('ap-timeline-badge');
const pendingEl    = document.getElementById('pending-card');
const pendingEmpty = document.getElementById('pending-empty');
const pendingBadge = document.getElementById('ap-pending-badge');
const contextEl    = document.getElementById('context-view');
const contextEmpty = document.getElementById('context-empty');
const metricsEl    = document.getElementById('metrics-view');
const metricsEmpty = document.getElementById('metrics-empty');
const auditEl      = document.getElementById('audit-list');
const auditEmpty   = document.getElementById('audit-empty');
const auditRefresh = document.getElementById('audit-refresh');

// turnId -> { el, entries: Map(id -> entryEl), seq, n }
const turns = new Map();
let currentTurnId = null;
let legacySeq = 0;

// ── Timeline ─────────────────────────────────────────────────────────────────
function turnGroup(turnId) {
    let g = turns.get(turnId);
    if (g) return g;
    const n = turns.size + 1;
    const wrap = el('div', { class: 'tl-turn', 'data-turn-id': turnId });
    wrap.appendChild(el('div', { class: 'tl-turn-title', text: t('turnLabel', { n }) }));
    g = { el: wrap, entries: new Map(), n };
    turns.set(turnId, g);
    timelineEl.appendChild(wrap);
    timelineEmpty.hidden = true;
    return g;
}

export function beginTurn(turnId) {
    currentTurnId = turnId || `local-${Date.now()}`;
    turnGroup(currentTurnId);
    updateBadge();
    return currentTurnId;
}

function updateBadge() {
    const g = currentTurnId ? turns.get(currentTurnId) : null;
    const n = g ? g.entries.size : 0;
    timelineBadge.hidden = n === 0;
    timelineBadge.textContent = String(n);
}

function statusNode(kind) {
    // kind: running | ok | error | warn
    const s = el('span', { class: `tl-status ${kind}` });
    if (kind === 'running') s.appendChild(el('span', { class: 'spinner-dot' }));
    else if (kind === 'ok') s.appendChild(icon('check'));
    else if (kind === 'error') s.appendChild(icon('close'));
    else s.appendChild(icon('alert'));
    return s;
}

function argsBlock(args) {
    if (args === undefined || args === null || (typeof args === 'object' && !Object.keys(args).length)) return null;
    const details = el('details', { class: 'tl-args' });
    details.appendChild(el('summary', { text: t('tlArgs') }));
    let text;
    try { text = typeof args === 'string' ? args : JSON.stringify(args, null, 2); } catch (e) { text = String(args); }
    details.appendChild(el('pre', { text }));
    return details;
}

function makeEntry({ id, name, args, status, meta, summary, cls }) {
    const entry = el('div', { class: `tl-entry ${cls || ''}`, 'data-entry-id': id });
    const head = el('div', { class: 'tl-head' });
    head.appendChild(statusNode(status));
    head.appendChild(el('span', { class: 'tl-name', text: name || '?', title: name || '' }));
    head.appendChild(el('span', { class: 'tl-meta', text: meta || '' }));
    entry.appendChild(head);
    if (summary) entry.appendChild(el('div', { class: 'tl-summary', text: summary }));
    const ab = argsBlock(args);
    if (ab) entry.appendChild(ab);
    return entry;
}

function upsertEntry(turnId, id, props) {
    const g = turnGroup(turnId);
    const fresh = makeEntry({ id, ...props });
    const old = g.entries.get(id);
    if (old) {
        // Keep the args the tool_call carried when the result has none.
        if (!props.args && old.querySelector('.tl-args')) fresh.appendChild(old.querySelector('.tl-args'));
        old.replaceWith(fresh);
    } else {
        g.el.appendChild(fresh);
    }
    g.entries.set(id, fresh);
    updateBadge();
    return fresh;
}

function findRunningByName(turnId, name) {
    const g = turns.get(turnId);
    if (!g) return null;
    for (const [id, node] of g.entries) {
        if (node.classList.contains('is-running') && node.querySelector('.tl-name').textContent === name) return id;
    }
    return null;
}

// The live SSE `confirmation` event wraps the action in `pending_action`; the
// persisted trace stores the pending action itself ({token, tool, arguments, …}).
function pendingOf(payload) {
    if (!payload) return {};
    if (payload.pending_action && typeof payload.pending_action === 'object') return payload.pending_action;
    return payload.token ? payload : {};
}

// Feed one SSE / trace event into the timeline. Returns nothing.
export function handleEvent(kind, payload = {}, turnId = currentTurnId) {
    if (!turnId) turnId = beginTurn(null);
    switch (kind) {
        case 'tool_call': {
            const id = payload.id || `${payload.name}-${++legacySeq}`;
            upsertEntry(turnId, id, { name: payload.name, args: payload.args, status: 'running', meta: t('tlRunning'), cls: 'is-running' });
            break;
        }
        case 'tool_result': {
            const id = payload.id || findRunningByName(turnId, payload.name) || `${payload.name}-${++legacySeq}`;
            const ok = payload.ok !== false;
            const bits = [];
            if (payload.duration_ms != null) bits.push(formatDuration(payload.duration_ms));
            // Singolare/plurale: "1 elemento" vs "N elementi".
            if (payload.count != null) bits.push(payload.count === 1 ? t('tlCountOne') : t('tlCount', { count: payload.count }));
            upsertEntry(turnId, id, {
                name: payload.name, status: ok ? 'ok' : 'error', meta: bits.join(' · '),
                summary: ok ? (payload.summary || '') : (payload.error || payload.summary || t('tlError')),
                cls: ok ? '' : 'is-error',
            });
            break;
        }
        case 'status': {   // legacy: {tool}
            if (payload.tool && !findRunningByName(turnId, payload.tool)) {
                upsertEntry(turnId, `legacy-${payload.tool}-${++legacySeq}`, { name: payload.tool, status: 'running', meta: t('tlRunning'), cls: 'is-running' });
            }
            break;
        }
        case 'tools':      // legacy: {tools:[...]} is announced BEFORE the calls run;
            break;         // entries come from tool_call (or legacy status) instead.
        case 'confirmation': {
            const pa = pendingOf(payload);
            const id = `confirm-${pa.token || ++legacySeq}`;
            upsertEntry(turnId, id, { name: pa.tool || '?', args: pa.arguments, status: 'warn', meta: t('tlPendingLabel'), summary: pa.summary || '', cls: 'is-confirm' });
            break;
        }
        case 'confirm_result': {
            const token = payload.token || (payload.pending_action && payload.pending_action.token);
            const id = `confirm-${token || ++legacySeq}`;
            const confirmed = payload.decision ? payload.decision === 'confirmed' : payload.confirmed !== false;
            const failed = payload.result_status === 'error' || payload.ok === false;
            upsertEntry(turnId, id, {
                name: payload.tool || (payload.pending_action && payload.pending_action.tool) || '?',
                status: !confirmed ? 'warn' : (failed ? 'error' : 'ok'),
                meta: confirmed ? t('tlConfirmed') : t('tlCancelled'),
                summary: failed ? (payload.error || t('tlError')) : (payload.summary || ''),
                cls: !confirmed ? 'is-confirm' : (failed ? 'is-error' : ''),
            });
            break;
        }
        case 'error': {
            upsertEntry(turnId, `error-${++legacySeq}`, { name: 'error', status: 'error', meta: payload.code || '', summary: payload.error || '', cls: 'is-error' });
            break;
        }
        case 'usage':
            setMetrics(payload);
            break;
        default:
            break;
    }
}

// Mark every still-running entry of the current turn as interrupted/errored.
export function finishTurn({ interrupted = false } = {}) {
    const g = currentTurnId ? turns.get(currentTurnId) : null;
    if (!g) return;
    for (const [id, node] of g.entries) {
        if (node.classList.contains('is-running')) {
            upsertEntry(currentTurnId, id, { name: node.querySelector('.tl-name').textContent, status: interrupted ? 'warn' : 'error', meta: interrupted ? t('interrupted') : t('tlError'), cls: interrupted ? 'is-confirm' : 'is-error' });
        }
    }
}

// Turn ended normally: legacy status-only entries (no tool_result ever comes
// for them) are marked done.
export function completeTurn() {
    const g = currentTurnId ? turns.get(currentTurnId) : null;
    if (!g) return;
    for (const [id, node] of g.entries) {
        if (id.startsWith('legacy-') && node.classList.contains('is-running')) {
            upsertEntry(currentTurnId, id, { name: node.querySelector('.tl-name').textContent, status: 'ok', meta: t('tlOk') });
        }
    }
}

export function clearTimeline() {
    turns.clear();
    currentTurnId = null;
    timelineEl.replaceChildren();
    timelineEmpty.hidden = false;
    updateBadge();
}

// Rebuild past turns from GET /conversations/<id>/trace.
export async function loadTrace(conversationId) {
    clearTimeline();
    clearPending();
    if (!conversationId) return;
    try {
        const r = await api.getTrace(conversationId);
        if (!r.ok) return;
        const events = Array.isArray(r.data.events) ? r.data.events : [];
        events.sort((a, b) => (a.turn_id === b.turn_id ? (a.seq || 0) - (b.seq || 0) : 0));
        let lastConfirmation = null;
        events.forEach((ev) => {
            const tid = ev.turn_id || 'unknown';
            let payload = ev.payload;
            if (typeof payload === 'string') { try { payload = JSON.parse(payload); } catch (e) { payload = { raw: payload }; } }
            payload = payload || {};
            if (ev.kind === 'tool_result' && payload.duration_ms == null && ev.duration_ms != null) payload.duration_ms = ev.duration_ms;
            if (ev.kind === 'usage' && payload.duration_ms == null && ev.duration_ms != null) payload.duration_ms = ev.duration_ms;
            if (ev.kind === 'confirmation') lastConfirmation = { turnId: tid, payload };
            if (ev.kind === 'confirm_result') lastConfirmation = null;
            handleEvent(ev.kind, payload, tid);
        });
        if (events.length) currentTurnId = events[events.length - 1].turn_id || currentTurnId;
        updateBadge();
        // A confirmation that was never decided and has not expired can still be acted on.
        const lastPa = lastConfirmation ? pendingOf(lastConfirmation.payload) : null;
        if (lastPa && lastPa.token) {
            const exp = Date.parse(lastPa.expires_at || '');
            if (!isNaN(exp) && exp > Date.now()) {
                currentTurnId = lastConfirmation.turnId;
                showPending({ pending_action: lastPa }, { focus: false });
            }
        }
    } catch (e) { /* the timeline just stays empty */ }
}

// ── Pending action (HITL) ────────────────────────────────────────────────────
let decisionHandler = null;   // async (confirmed, pendingAction) => {ok, status, data}

export function onDecision(fn) { decisionHandler = fn; }

export function clearPending() {
    pendingEl.replaceChildren();
    pendingEmpty.hidden = false;
    pendingBadge.hidden = true;
}

function argsTable(args) {
    const table = el('table', { class: 'pending-args' });
    const entries = (args && typeof args === 'object') ? Object.entries(args) : [];
    if (!entries.length) return null;
    entries.forEach(([k, v]) => {
        let text;
        if (v === null || v === undefined || v === '') text = '—';
        else if (Array.isArray(v) && v.every((x) => x === null || typeof x !== 'object')) text = v.join(', ') || '—';
        else if (typeof v === 'object') { try { text = JSON.stringify(v); } catch (e) { text = String(v); } }
        else text = String(v);
        table.appendChild(el('tr', {}, [el('th', { scope: 'row', text: k }), el('td', { text })]));
    });
    return table;
}

export function showPending(confirmation, { focus = true } = {}) {
    const pa = pendingOf(confirmation);
    pendingEl.replaceChildren();
    pendingEmpty.hidden = true;
    pendingBadge.hidden = false;

    const card = el('div', { class: 'pending-card', role: 'group', 'aria-labelledby': 'pending-card-title', 'data-token': pa.token || '' });
    card.appendChild(el('p', { class: 'pending-title', id: 'pending-card-title' }, [icon('alert'), t('confirmTitle')]));
    if (pa.summary) card.appendChild(el('p', { class: 'pending-summary', text: pa.summary }));
    card.appendChild(el('p', { class: 'pending-tool' }, [`${t('pendingTool')}: `, el('strong', { text: pa.tool || '?' })]));
    const table = argsTable(pa.arguments);
    if (table) card.appendChild(table);
    if (pa.expires_at) card.appendChild(el('p', { class: 'pending-note', text: `${t('pendingExpires')}: ${formatTime(pa.expires_at)}` }));
    card.appendChild(el('p', { class: 'pending-note', text: t('confirmNote') }));

    const status = el('p', { class: 'pending-status', 'aria-live': 'polite' });
    const yes = el('button', { type: 'button', class: 'btn btn-primary', id: 'pending-confirm' }, [icon('check'), t('confirmYes')]);
    const no = el('button', { type: 'button', class: 'btn', id: 'pending-cancel' }, [icon('close'), t('confirmNo')]);
    const actions = el('div', { class: 'pending-actions' }, [yes, no]);
    card.appendChild(actions);
    card.appendChild(status);
    pendingEl.appendChild(card);

    const decide = async (confirmed) => {
        yes.disabled = true; no.disabled = true;
        status.textContent = t('confirmSending');
        let res = { ok: false, status: 0, data: {} };
        try {
            res = decisionHandler ? await decisionHandler(confirmed, pa, confirmation) : res;
        } catch (e) { res = { ok: false, status: 0, data: {} }; }
        let notice = '';
        let kind = 'ok';
        if (res.ok) {
            const failed = res.data && res.data.result_status === 'error';
            if (!confirmed) notice = t('cancelledOk');
            else if (failed) { notice = t('confirmedFailed', { error: res.data.error || '' }); kind = 'error'; }
            else notice = t('confirmedOk');
            handleEvent('confirm_result', { token: pa.token, tool: pa.tool, confirmed, result_status: failed ? 'error' : 'ok', error: res.data && res.data.error, summary: pa.summary }, currentTurnId);
        } else {
            kind = 'error';
            if (res.status === 404) notice = t('confirmExpired');
            else if (res.status === 409) notice = t('confirmAlreadyUsed');
            else if (res.status === 403) notice = t('confirmForbidden');
            else notice = (res.data && res.data.error) || t('serverError', { status: res.status });
        }
        status.textContent = notice;
        toast(notice, kind === 'error' ? 'error' : (confirmed ? 'ok' : 'warn'));
        setTimeout(() => { if (pendingEl.contains(card)) clearPending(); }, res.ok ? 1800 : 5000);
        refreshAudit();
    };
    yes.addEventListener('click', () => decide(true));
    no.addEventListener('click', () => decide(false));

    const toggle = document.querySelector('#ap-pending .ap-section-toggle');
    if (toggle && toggle.getAttribute('aria-expanded') === 'false') toggle.click();
    if (!focus) return;
    if (isMobile()) setPanel('agent-panel', true);
    // Bring the whole section (header + card) into view, then focus Confirm.
    const section = document.getElementById('ap-pending');
    const scroller = document.querySelector('#agent-panel .agent-sections');
    if (section && scroller) {
        scroller.scrollTop += section.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    }
    yes.focus({ preventScroll: true });
}

// ── Context ──────────────────────────────────────────────────────────────────
function labelOf(obj, keys) {
    for (const k of keys) if (obj && obj[k] !== undefined && obj[k] !== null && obj[k] !== '') return String(obj[k]);
    return null;
}

function itemLine(obj, primaryKeys, secondaryKeys) {
    if (typeof obj !== 'object' || obj === null) return el('li', { text: String(obj) });
    const primary = labelOf(obj, primaryKeys) || '—';
    const secondary = labelOf(obj, secondaryKeys);
    const li = el('li', { text: primary });
    if (secondary && secondary !== primary) li.appendChild(el('span', { class: 'muted', text: ` · ${secondary}` }));
    return li;
}

export async function refreshContext(conversationId) {
    contextEl.replaceChildren();
    if (!conversationId) { contextEmpty.hidden = false; return; }
    try {
        const r = await api.getContext(conversationId);
        const ctx = (r.ok && r.data && !r.data.error) ? r.data : null;
        if (!ctx) { contextEmpty.hidden = false; return; }
        const projects = ctx.projects && typeof ctx.projects === 'object' ? Object.values(ctx.projects) : [];
        const engagements = Array.isArray(ctx.last_queried_engagements) ? ctx.last_queried_engagements : [];
        const results = Array.isArray(ctx.last_search_results) ? ctx.last_search_results : [];
        const blocks = [];
        if (projects.length) {
            const ul = el('ul', { class: 'ctx-list' });
            projects.forEach((p) => {
                const roles = Array.isArray(p.roles) ? p.roles.map((r) => r.title || r.role || '').filter(Boolean).join(', ') : '';
                const li = el('li', { text: p.name || '—' });
                if (roles) li.appendChild(el('span', { class: 'muted', text: ` · ${roles}` }));
                ul.appendChild(li);
            });
            blocks.push(el('div', { class: 'ctx-block' }, [el('p', { class: 'ctx-title', text: `${t('ctxProjects')} (${projects.length})` }), ul]));
        }
        if (engagements.length) {
            const ul = el('ul', { class: 'ctx-list' });
            engagements.slice(0, 8).forEach((x, i) => {
                const li = itemLine(x, ['engagement_name', 'name', 'title', 'engagement_id', 'id'], ['engagement_id', 'id', 'expected_start', 'status']);
                li.prepend(document.createTextNode(`${i + 1}. `));
                ul.appendChild(li);
            });
            blocks.push(el('div', { class: 'ctx-block' }, [el('p', { class: 'ctx-title', text: `${t('ctxEngagements')} (${engagements.length})` }), ul]));
        }
        if (results.length) {
            const ul = el('ul', { class: 'ctx-list' });
            results.slice(0, 8).forEach((x, i) => {
                // Consultant records carry first_name + last_name; join them for the label.
                const joined = x && typeof x === 'object' ? [x.first_name, x.last_name].filter(Boolean).join(' ') : '';
                const li = itemLine(joined ? { ...x, full_name: x.full_name || joined } : x,
                    ['full_name', 'name', 'consultant_id', 'id'], ['role', 'consultant_id', 'id']);
                li.prepend(document.createTextNode(`${i + 1}. `));
                ul.appendChild(li);
            });
            blocks.push(el('div', { class: 'ctx-block' }, [el('p', { class: 'ctx-title', text: `${t('ctxResults')} (${results.length})` }), ul]));
        }
        if (!blocks.length) { contextEmpty.hidden = false; return; }
        contextEmpty.hidden = true;
        blocks.forEach((b) => contextEl.appendChild(b));
    } catch (e) {
        contextEmpty.hidden = false;
    }
}

// ── Metrics ──────────────────────────────────────────────────────────────────
function fmtInt(n) { return (n === null || n === undefined || isNaN(n)) ? '—' : Number(n).toLocaleString(); }

export function setMetrics(usage) {
    if (!usage) return;
    metricsEl.replaceChildren();
    metricsEmpty.hidden = true;
    metricsEl.hidden = false;
    const cell = (label, value, wide) => el('div', { class: wide ? 'wide' : '' }, [el('dt', { text: label }), el('dd', { text: value, title: value })]);
    let cost = usage.cost_usd;
    if ((cost === null || cost === undefined) && usage.prompt_tokens != null) {
        const p = getModelPricing(usage.model || state.model);
        if (p && (p.prompt > 0 || p.completion > 0)) cost = usage.prompt_tokens * p.prompt + (usage.completion_tokens || 0) * p.completion;
    }
    const costText = (cost === null || cost === undefined || isNaN(cost)) ? '—' : (cost < 0.01 ? `$${Number(cost).toFixed(5)}` : `$${Number(cost).toFixed(4)}`);
    metricsEl.appendChild(cell(t('mModel'), usage.model || state.model || '—', true));
    metricsEl.appendChild(cell(t('mTokensIn'), fmtInt(usage.prompt_tokens)));
    metricsEl.appendChild(cell(t('mTokensOut'), fmtInt(usage.completion_tokens)));
    metricsEl.appendChild(cell(t('mTotal'), fmtInt(usage.total_tokens)));
    metricsEl.appendChild(cell(t('mCost'), costText));
    metricsEl.appendChild(cell(t('mLatency'), usage.duration_ms != null ? formatDuration(usage.duration_ms) : '—'));
    metricsEl.appendChild(cell(t('mCalls'), fmtInt(usage.llm_calls)));
}

export function clearMetrics() {
    metricsEl.replaceChildren();
    metricsEl.hidden = true;
    metricsEmpty.hidden = false;
}

// ── Audit ────────────────────────────────────────────────────────────────────
export async function refreshAudit() {
    try {
        const r = await api.getAudit(20);
        if (!r.ok) return;
        const entries = Array.isArray(r.data.entries) ? r.data.entries : [];
        auditEl.replaceChildren();
        auditEmpty.hidden = entries.length > 0;
        entries.forEach((a) => {
            const li = el('li', { class: 'audit-item' });
            const head = el('div', { class: 'audit-head' });
            const decision = a.decision === 'cancelled' ? 'cancelled' : 'confirmed';
            const rs = a.result_status || (decision === 'cancelled' ? 'cancelled' : 'ok');
            head.appendChild(el('span', { class: `tag ${decision === 'cancelled' ? 'tag-warn' : (rs === 'error' ? 'tag-error' : 'tag-ok')}`, text: decision === 'cancelled' ? t('auditCancelled') : (rs === 'error' ? t('auditError') : t('auditConfirmed')) }));
            head.appendChild(el('span', { class: 'audit-tool', text: a.tool || '?', title: a.tool || '' }));
            head.appendChild(el('span', { class: 'audit-ts', text: formatTime(a.ts) }));
            li.appendChild(head);
            const summary = a.summary || a.error || '';
            if (summary) li.appendChild(el('div', { class: 'audit-summary', text: summary }));
            auditEl.appendChild(li);
        });
    } catch (e) { /* keep whatever is shown */ }
}

export function resetForConversation() {
    clearTimeline();
    clearPending();
    clearMetrics();
    contextEl.replaceChildren();
    contextEmpty.hidden = false;
}

export function initAgentPanel() {
    if (auditRefresh) auditRefresh.addEventListener('click', refreshAudit);
    refreshAudit();
}
