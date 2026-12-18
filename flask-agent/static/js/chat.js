// Chat pane: message rendering (user / assistant with sanitized Markdown),
// streaming over SSE (contract v1), the steps of the running turn, the gate that
// holds a proposed write (gate.js), Stop (AbortController), Copy / Regenerate,
// follow-up chips, empty state, textarea autogrow, the "/" command palette and
// the busy state. Every agent event is also forwarded to the Agent panel
// (timeline, metrics, context).

import { api, streamChat } from './api.js';
import { state, t, i18n, emit, on } from './state.js';
import { el, icon, toast, isMobile } from './ui.js';
import { setMarkdown } from './markdown.js';
import { setActiveConversation, loadConversations } from './conversations.js';
import { createGate, outcomeOf, recordIdOf, isWriteTool } from './gate.js';
import { createSteps } from './steps.js';
import * as agent from './agentPanel.js';

const chatContainer = document.getElementById('chat-container');
const chatScroll    = document.getElementById('chat-scroll');
const chatForm      = document.getElementById('chat-form');
const userInput     = document.getElementById('user-input');
const sendButton    = document.getElementById('send-button');
const stopButton    = document.getElementById('stop-button');
const cmdPalette    = document.getElementById('cmd-palette');
const emptyTpl      = document.getElementById('empty-state-tpl');

let controller = null;          // AbortController of the running turn

// ── Helpers ──────────────────────────────────────────────────────────────────
const lang = () => i18n.getLang();

// Stick to the bottom while the user has not scrolled up to read something.
let stickToBottom = true;

function nearBottom() {
    return chatScroll.scrollHeight - chatScroll.scrollTop - chatScroll.clientHeight < 120;
}

function scrollToBottom(force = false) {
    if (force) stickToBottom = true;
    if (stickToBottom) chatScroll.scrollTo({ top: chatScroll.scrollHeight, behavior: 'instant' });
}

function timeLabel(iso) {
    const d = iso ? new Date(iso) : new Date();
    if (isNaN(d.getTime())) return '';
    return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
}

// function_calls entries are {function: "<name>", arguments, result|error}; be
// lenient with {name} / {function: {name}} shapes too.
function toolNamesOf(functionCalls) {
    return (Array.isArray(functionCalls) ? functionCalls : [])
        .map((fc) => {
            if (!fc) return '';
            const f = fc.function !== undefined ? fc.function : fc.name;
            return (f && typeof f === 'object') ? f.name : f;
        })
        .filter((n) => typeof n === 'string' && n);
}

// ── Empty state ──────────────────────────────────────────────────────────────
export function showEmptyState() {
    chatContainer.replaceChildren();
    if (!emptyTpl) return;
    const node = emptyTpl.content.firstElementChild.cloneNode(true);
    i18n.applyTranslations(node);
    node.querySelectorAll('.example-btn').forEach((btn) => {
        btn.addEventListener('click', () => sendMessage(btn.dataset.message));
    });
    chatContainer.appendChild(node);
    chatScroll.scrollTop = 0;
}

function removeEmptyState() {
    const es = chatContainer.querySelector('.empty-state');
    if (es) es.remove();
}

// Drop a prompt into the input (help guide) ready to be sent.
export function usePrompt(msg) {
    if (!msg) return;
    userInput.value = msg;
    autogrow();
    userInput.focus();
}

// ── Message DOM ──────────────────────────────────────────────────────────────
// Build a message row. Returns handles to the parts callers fill in.
function addMessage(role, { text = '', createdAt = null, markdown = role === 'assistant', turnId = '' } = {}) {
    removeEmptyState();
    const mine = role === 'user';
    const meta = el('div', { class: `bubble-meta${mine ? ' sr-only' : ''}` }, [
        el('span', { class: 'bubble-author', text: mine ? t('userLabel') : t('assistantLabel') }),
        el('time', { class: 'bubble-time', text: timeLabel(createdAt) }),
    ]);
    const bubble = el('div', { class: `bubble${markdown ? ' md' : ''}` });
    if (text) {
        if (markdown) setMarkdown(bubble, text); else bubble.textContent = text;
    }
    const wrap = el('div', { class: 'bubble-wrap' }, [meta, bubble]);
    const row = el('div', { class: `message ${role}`, 'data-turn-id': turnId }, [wrap]);
    chatContainer.appendChild(row);
    return { row, wrap, bubble, meta };
}

// Put the steps of the turn between the author line and the answer.
function addSteps(reply, options) {
    reply.steps = createSteps(options);
    reply.wrap.insertBefore(reply.steps.node, reply.bubble);
    return reply.steps;
}

async function copyText(text) {
    try {
        if (navigator.clipboard && window.isSecureContext) {
            await navigator.clipboard.writeText(text);
        } else {
            const ta = el('textarea', { class: 'sr-only', 'aria-hidden': 'true' });
            ta.value = text;
            document.body.appendChild(ta);
            ta.select();
            document.execCommand('copy');
            ta.remove();
        }
        toast(t('copied'), 'ok');
    } catch (e) {
        toast(t('copyFailed'), 'error');
    }
}

// Only the latest answer can be regenerated: creating a new button removes the old one.
function regenButton() {
    chatContainer.querySelectorAll('.regen-btn').forEach((b) => b.remove());
    return el('button', {
        type: 'button', class: 'btn regen-btn', title: t('regenerateBtn'), 'aria-label': t('regenerateBtn'),
        onclick: () => { if (state.lastUserMessage) sendMessage(state.lastUserMessage); },
    }, [icon('refresh'), el('span', { text: t('regenerateBtn') })]);
}

function addActions(wrap, text, { regenerate = true } = {}) {
    const actions = el('div', { class: 'bubble-actions' });
    actions.appendChild(el('button', {
        type: 'button', class: 'btn copy-btn', title: t('copyBtn'), 'aria-label': t('copyBtn'),
        onclick: () => copyText(text),
    }, [icon('copy'), el('span', { text: t('copyBtn') })]));
    if (regenerate) actions.appendChild(regenButton());
    wrap.appendChild(actions);
}

// Follow-up chips, chosen by the intent of the tools used in the turn.
const FOLLOW_UPS = [
    [['list_all_engagements', 'list_understaffed_engagements'], ['fuEngagementsGap', 'fuEngagementsOpen']],
    [['search_consultants', 'get_consultant_by_name'], ['fuSearchAvail', 'fuSearchTrain']],
    [['analyze_skill_gap'], ['fuGapCourses', 'fuGapOpen']],
    [['get_course_recommendations'], ['fuCoursesEnroll']],
    [['list_staffing_requests', 'get_staffing_request_details'], ['fuRequestsProposals']],
];

function followUpKeys(tools) {
    const keys = [];
    FOLLOW_UPS.forEach(([names, chips]) => {
        if (tools.some((n) => names.includes(n))) chips.forEach((k) => { if (!keys.includes(k)) keys.push(k); });
    });
    if (!keys.length) keys.push('fuDefaultEngagements', 'fuDefaultRequests');
    return keys.slice(0, 3);
}

function addFollowUps(wrap, tools) {
    chatContainer.querySelectorAll('.followups').forEach((f) => f.remove());
    const box = el('div', { class: 'followups', role: 'group', 'aria-label': t('followUpTitle') },
        [el('span', { class: 'followups-title', text: t('followUpTitle') })]);
    followUpKeys(tools).forEach((key) => {
        const text = t(key);
        box.appendChild(el('button', { type: 'button', class: 'chip', text, onclick: () => sendMessage(text) }));
    });
    wrap.appendChild(box);
}

// ── Rendering a stored conversation ──────────────────────────────────────────
// Results of the writes confirmed in the open conversation, "turn/tool" -> JSON
// text: the receipt takes the record id from here.
const storedResults = new Map();

export function renderConversation(messages) {
    const rows = Array.isArray(messages) ? messages : [];
    if (!rows.some((m) => m.role === 'user' || (m.role === 'assistant' && m.content))) {
        showEmptyState();
        return;
    }
    chatContainer.replaceChildren();
    chatContainer.classList.remove('is-opening');
    void chatContainer.offsetWidth;   // restart the fade when switching quickly
    chatContainer.classList.add('is-opening');
    storedResults.clear();
    let pendingTools = [];
    let lastAssistant = null;
    state.lastUserMessage = '';
    rows.forEach((m) => {
        if (m.role === 'user') {
            pendingTools = [];
            state.lastUserMessage = m.content || '';
            addMessage('user', { text: m.content || '', createdAt: m.created_at, markdown: false });
        } else if (m.role === 'assistant') {
            (m.tool_calls || []).forEach((tc) => {
                const name = (tc && tc.function && tc.function.name) || (tc && tc.name);
                if (name) pendingTools.push(name);
            });
            if (!m.content) return;   // intermediate tool-calling step
            const parts = addMessage('assistant', { text: m.content, createdAt: m.created_at, turnId: m.turn_id || '' });
            // A write is drawn as a gate (see restoreGates), not as a step.
            addSteps(parts, { names: pendingTools.filter((n) => !isWriteTool(n)) });
            addActions(parts.wrap, m.content, { regenerate: false });
            lastAssistant = { parts, tools: pendingTools };
            pendingTools = [];
        } else if (m.role === 'tool' && isWriteTool(m.name)) {
            storedResults.set(`${m.turn_id}/${m.name}`, m.content);
        }
        // Other tool / system rows are part of the trace, not of the chat.
    });
    if (lastAssistant) {
        const bar = lastAssistant.parts.wrap.querySelector('.bubble-actions');
        if (bar && state.lastUserMessage) bar.appendChild(regenButton());
        addFollowUps(lastAssistant.parts.wrap, lastAssistant.tools);
    }
    scrollToBottom(true);
}

// The trace knows which turns proposed a write and how each one ended: put the
// gate back where it was, still open or as a receipt.
function restoreGates({ conversationId, writes }) {
    if (conversationId !== state.conversationId) return;
    writes.forEach(({ turnId, pa, result }) => {
        const rows = [...chatContainer.querySelectorAll('.message.assistant')].filter((r) => r.dataset.turnId === turnId);
        if (!rows.length || rows.some((r) => r.querySelector('.gate'))) return;
        // The proposal is followed, once decided, by the message with the outcome.
        const row = rows[result ? Math.max(rows.length - 2, 0) : rows.length - 1];
        let outcome = null;
        if (result) {
            const cancelled = result.decision === 'cancelled';
            let stored = null;
            try { stored = JSON.parse(storedResults.get(`${turnId}/${pa.tool}`)); } catch (e) { /* truncated or missing */ }
            outcome = {
                state: cancelled ? 'cancelled' : (result.ok === false ? 'failed' : 'recorded'),
                error: result.error, auditId: result.audit_id, recordId: recordIdOf(pa.tool, stored),
            };
            if (cancelled && rows.length > 1) rows[rows.length - 1].remove();   // the receipt says it
        }
        row.querySelectorAll('.bubble-actions').forEach((n) => n.remove());
        mountGate({ row, wrap: row.querySelector('.bubble-wrap'), bubble: row.querySelector('.bubble') }, pa, outcome);
    });
    scrollToBottom();
}

// ── Busy state ───────────────────────────────────────────────────────────────
function setBusy(busy) {
    state.busy = busy;
    sendButton.disabled = busy;
    sendButton.classList.toggle('busy', busy);
    sendButton.setAttribute('aria-busy', busy ? 'true' : 'false');
    stopButton.hidden = !busy;
    chatContainer.setAttribute('aria-busy', busy ? 'true' : 'false');
}

export function stopStreaming() {
    if (controller) controller.abort();
}

// ── Commands ─────────────────────────────────────────────────────────────────
const COMMANDS = [
    { name: '/compact', label: () => t('cmdCompact'), desc: () => t('cmdCompactDesc') },
];
let paletteIndex = 0;
let paletteItems = [];

function paletteOpen() { return !cmdPalette.hidden; }

function closePalette() {
    cmdPalette.hidden = true;
    cmdPalette.replaceChildren();
    userInput.removeAttribute('aria-activedescendant');
    userInput.setAttribute('aria-expanded', 'false');
}

function renderPalette() {
    const v = userInput.value;
    if (!v.startsWith('/') || /\s/.test(v)) { closePalette(); return; }
    paletteItems = COMMANDS.filter((c) => c.name.startsWith(v.toLowerCase()));
    cmdPalette.replaceChildren();
    if (!paletteItems.length) {
        cmdPalette.appendChild(el('div', { class: 'cmd-item cmd-empty', text: t('cmdNoMatch') }));
    }
    paletteIndex = Math.min(paletteIndex, Math.max(paletteItems.length - 1, 0));
    paletteItems.forEach((c, i) => {
        const item = el('div', {
            class: 'cmd-item' + (i === paletteIndex ? ' focused' : ''), role: 'option', id: `cmd-opt-${i}`,
            'aria-selected': i === paletteIndex ? 'true' : 'false',
        }, [el('span', { class: 'cmd-name', text: c.label() }), el('span', { class: 'cmd-desc', text: c.desc() })]);
        item.addEventListener('mousedown', (e) => { e.preventDefault(); runCommand(c.name); });
        cmdPalette.appendChild(item);
    });
    cmdPalette.hidden = false;
    userInput.setAttribute('aria-expanded', 'true');
    if (paletteItems.length) userInput.setAttribute('aria-activedescendant', `cmd-opt-${paletteIndex}`);
}

function runCommand(name) {
    closePalette();
    userInput.value = '';
    autogrow();
    if (name === '/compact') compact();
}

async function compact() {
    if (!state.conversationId) { toast(t('compactNothing'), 'warn'); return; }
    try {
        const r = await api.compactConversation(state.conversationId, lang(), state.model || undefined);
        if (!r.ok) throw new Error(`HTTP ${r.status}`);
        toast(r.data.success ? t('compactDone') : t('compactNothing'), r.data.success ? 'ok' : 'warn');
    } catch (e) {
        toast(t('compactError'), 'error');
    }
}

// ── Sending a message (streaming turn) ───────────────────────────────────────
export async function sendMessage(rawText) {
    const text = String(rawText || '').trim();
    if (!text || state.busy) return;
    if (text.toLowerCase() === '/compact') { runCommand('/compact'); return; }

    closePalette();
    userInput.value = '';
    autogrow();
    chatContainer.querySelectorAll('.followups').forEach((f) => f.remove());
    state.lastUserMessage = text;
    addMessage('user', { text, markdown: false });
    const reply = addMessage('assistant');
    const steps = addSteps(reply, { live: true });
    reply.row.classList.add('is-running');
    scrollToBottom(true);

    setBusy(true);
    controller = new AbortController();
    const myController = controller;

    let answer = '';
    let tools = [];
    let terminal = null;          // 'done' | 'confirmation' | 'error'
    let renderQueued = false;

    const renderAnswer = () => {
        renderQueued = false;
        if (terminal || myController.signal.aborted) return;
        setMarkdown(reply.bubble, answer);
        scrollToBottom();
    };
    const queueRender = () => {
        if (renderQueued) return;
        renderQueued = true;
        requestAnimationFrame(renderAnswer);
    };

    const onEvent = (kind, data) => {
        if (myController.signal.aborted) return;
        data = data || {};
        switch (kind) {
            case 'meta':
                if (data.conversation_id && data.conversation_id !== state.conversationId) {
                    setActiveConversation(data.conversation_id);
                }
                agent.beginTurn(data.turn_id);
                reply.row.dataset.turnId = data.turn_id || '';
                break;
            case 'delta':
                if (!answer) steps.settle();
                answer += data.text || '';
                queueRender();
                break;
            case 'tool_call':
            case 'status': {
                const name = data.name || data.tool;
                if (name) {
                    tools.push(name);
                    steps.start(data.id, name);
                    scrollToBottom();
                }
                agent.handleEvent(kind, data);
                if (kind === 'tool_call') emit('agent:activity');
                break;
            }
            case 'tool_result':
                agent.handleEvent(kind, data);
                steps.finish(data.id, data);
                break;
            case 'tools':
                (data.tools || []).forEach((n) => tools.push(n));
                agent.handleEvent(kind, data);
                break;
            case 'usage':
                agent.handleEvent('usage', data);
                break;
            case 'confirmation':
                terminal = 'confirmation';
                finishConfirmation(reply, data);
                break;
            case 'error':
                terminal = 'error';
                agent.handleEvent('error', data);
                showError(reply, data.error || t('serverError', { status: data.code || '' }));
                break;
            case 'done':
                terminal = 'done';
                if (data.conversation_id && data.conversation_id !== state.conversationId) {
                    setActiveConversation(data.conversation_id);
                }
                if (typeof data.response === 'string' && data.response) answer = data.response;
                tools = tools.concat(toolNamesOf(data.function_calls));
                agent.completeTurn();
                finishAnswer(reply, answer, tools);
                if (data.usage) agent.setMetrics(data.usage);
                break;
            default:          // heartbeat and unknown kinds
                break;
        }
    };

    try {
        const res = await streamChat({
            message: text, model: state.model || undefined, lang: lang(),
            conversation_id: state.conversationId || undefined,
        }, { signal: myController.signal, onEvent });

        if (!res.streamed) {
            // Plain JSON: validation error, rate limit, /compact, …
            const d = res.data || {};
            if (d.conversation_id && d.conversation_id !== state.conversationId) setActiveConversation(d.conversation_id);
            if (!res.ok || d.error) {
                showError(reply, d.error || t('serverError', { status: res.status }));
            } else {
                finishAnswer(reply, d.response || t('noResponse'), toolNamesOf(d.function_calls));
            }
        } else if (!terminal) {
            // Stream closed without a terminal event: keep what arrived.
            agent.finishTurn({ interrupted: false });
            if (answer) finishAnswer(reply, answer, tools);
            else showError(reply, t('connError'));
        }
    } catch (err) {
        if (err && err.name === 'AbortError') {
            agent.finishTurn({ interrupted: true });
            finishInterrupted(reply, answer);
        } else {
            agent.finishTurn({ interrupted: false });
            showError(reply, t('connError'));
        }
    } finally {
        if (controller === myController) controller = null;
        setBusy(false);
        reply.row.classList.remove('is-running');
        if (state.conversationId) {
            loadConversations();
            agent.refreshContext(state.conversationId);
        }
        if (!isMobile() && terminal !== 'confirmation') userInput.focus();
    }
}

function finishAnswer(reply, text, tools) {
    if (reply.steps) reply.steps.settle();
    reply.bubble.classList.add('md');
    setMarkdown(reply.bubble, text || t('noResponse'));
    reply.meta.querySelector('.bubble-time').textContent = timeLabel();
    addActions(reply.wrap, text || '');
    addFollowUps(reply.wrap, tools);
    scrollToBottom();
}

function finishInterrupted(reply, text) {
    reply.steps.interrupt();
    if (text) setMarkdown(reply.bubble, text);
    reply.wrap.appendChild(el('div', { class: 'bubble-interrupted' }, [icon('alert'), t('interrupted')]));
    if (text) addActions(reply.wrap, text);
    scrollToBottom();
}

function showError(reply, message) {
    if (reply.steps) reply.steps.interrupt();
    reply.bubble.classList.remove('md');
    reply.bubble.classList.add('is-error');
    reply.bubble.replaceChildren(el('span', { class: 'bubble-error' }, [icon('alert'), el('span', { text: message })]));
    addActions(reply.wrap, message);
    scrollToBottom();
}

// ── Writes: the gate ─────────────────────────────────────────────────────────
// The card says what the text of the message says, so the text gives way to it.
function mountGate(reply, pa, outcome = null) {
    const gate = createGate(pa, { outcome, onDecide: (confirmed) => decide(confirmed, pa, reply) });
    reply.bubble.hidden = true;
    reply.bubble.after(gate);
    return gate;
}

// Bring the whole card into view; if it is taller than the pane, start from its
// top, so nobody meets the Confirm button before what it confirms.
function scrollToGate(gate) {
    if (!stickToBottom) return;
    scrollToBottom();
    const hidden = gate.getBoundingClientRect().top - chatScroll.getBoundingClientRect().top - 12;
    if (hidden < 0) chatScroll.scrollTop += hidden;
}

// A write tool was requested: the turn ends here, until the user decides.
function finishConfirmation(reply, data) {
    const pa = data.pending_action || {};
    reply.steps.settle({ instant: true });
    agent.handleEvent('confirmation', data);
    if (data.usage) agent.setMetrics(data.usage);
    if (!pa.token) {
        setMarkdown(reply.bubble, data.response || pa.summary || '');
        return;
    }
    const gate = mountGate(reply, pa);
    scrollToGate(gate);
    // Focus the card, never its Confirm button: an Enter typed a moment too late
    // must not approve a write. Leave the focus alone if the user is typing.
    if (!userInput.value) gate.focus({ preventScroll: true });
}

// Send the decision. Resolves to {outcome}, or {error, final} if none was taken.
async function decide(confirmed, pa, reply) {
    const res = await api.confirmAction({ token: pa.token, confirmed, lang: lang(), model: state.model || undefined });
    const d = res.data || {};
    if (!res.ok) {
        const known = { 404: 'confirmExpired', 409: 'confirmAlreadyUsed' }[res.status];
        if (known) return { error: t(known), final: true };
        return { error: d.error || t('serverError', { status: res.status }), final: res.status === 403 };
    }
    const outcome = outcomeOf(confirmed, pa, d);
    const turnId = reply.row.dataset.turnId || undefined;
    agent.handleEvent('confirm_result', {
        token: pa.token, tool: pa.tool, confirmed, ok: outcome.state !== 'failed', error: outcome.error, summary: pa.summary,
    }, turnId);
    agent.refreshAudit();
    if (confirmed) {
        finishAnswer(addMessage('assistant', { turnId }), d.response || t('confirmedOk'), toolNamesOf(d.function_calls));
        if (d.usage) agent.setMetrics(d.usage);
    } else {
        addFollowUps(reply.wrap, []);
    }
    if (state.conversationId) {
        agent.refreshContext(state.conversationId);
        loadConversations();
    }
    return { outcome };
}

// ── Input: autogrow, Enter/Shift+Enter, palette keys ─────────────────────────
function autogrow() {
    userInput.style.height = 'auto';
    userInput.style.height = `${Math.min(userInput.scrollHeight, 200)}px`;
}

export function initChat() {
    chatForm.addEventListener('submit', (e) => {
        e.preventDefault();
        sendMessage(userInput.value);
    });
    stopButton.addEventListener('click', stopStreaming);
    // Programmatic scrolls always land at the bottom, so any scroll that ends
    // away from it was the user's: stop following the stream until they return.
    chatScroll.addEventListener('scroll', () => { stickToBottom = nearBottom(); }, { passive: true });

    // Short placeholder on narrow screens (the long one wraps and gets clipped).
    const mq = window.matchMedia('(max-width: 560px)');
    const syncPlaceholder = () => { userInput.placeholder = t(mq.matches ? 'inputPlaceholderShort' : 'inputPlaceholder'); };
    mq.addEventListener('change', syncPlaceholder);
    on('lang:changed', syncPlaceholder);
    syncPlaceholder();
    userInput.setAttribute('aria-controls', 'cmd-palette');
    userInput.setAttribute('aria-expanded', 'false');
    userInput.addEventListener('input', () => { autogrow(); paletteIndex = 0; renderPalette(); });
    userInput.addEventListener('blur', () => setTimeout(closePalette, 120));
    userInput.addEventListener('keydown', (e) => {
        if (paletteOpen() && paletteItems.length) {
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
                e.preventDefault();
                const n = paletteItems.length;
                paletteIndex = (paletteIndex + (e.key === 'ArrowDown' ? 1 : n - 1)) % n;
                renderPalette();
                return;
            }
            if ((e.key === 'Enter' && !e.shiftKey) || e.key === 'Tab') {
                e.preventDefault();
                runCommand(paletteItems[paletteIndex].name);
                return;
            }
        }
        if (e.key === 'Escape' && paletteOpen()) { e.preventDefault(); closePalette(); return; }
        if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
            e.preventDefault();
            sendMessage(userInput.value);
        }
    });

    on('trace:loaded', restoreGates);

    // Switching conversation while a turn streams aborts that turn.
    on('conversation:new', () => { stopStreaming(); state.lastUserMessage = ''; });
    on('conversation:opened', () => stopStreaming());

    // Language switch: refresh the follow-up chips / labels of the last answer.
    on('lang:changed', () => {
        chatContainer.querySelectorAll('.bubble-author').forEach((n) => {
            n.textContent = n.closest('.message.user') ? t('userLabel') : t('assistantLabel');
        });
    });
    autogrow();
}
