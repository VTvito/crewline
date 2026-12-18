// Chat pane: message rendering (user / assistant with sanitized Markdown),
// streaming over SSE (contract v1), inline tool status, Stop (AbortController),
// Copy / Regenerate, follow-up chips, empty state, textarea autogrow, the "/"
// command palette and the busy state. Every agent event is also forwarded to the
// Agent panel (timeline, pending action, metrics, context).

import { api, streamChat } from './api.js';
import { state, t, i18n, emit, on } from './state.js';
import { el, icon, toast, setPanel, isMobile } from './ui.js';
import { setMarkdown } from './markdown.js';
import { setActiveConversation, loadConversations } from './conversations.js';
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
        btn.addEventListener('click', () => usePrompt(btn.dataset.message));
    });
    chatContainer.appendChild(node);
    chatScroll.scrollTop = 0;
}

function removeEmptyState() {
    const es = chatContainer.querySelector('.empty-state');
    if (es) es.remove();
}

// Drop a prompt into the input (examples, help guide) ready to be sent.
export function usePrompt(msg) {
    if (!msg) return;
    userInput.value = msg;
    autogrow();
    userInput.focus();
}

// ── Message DOM ──────────────────────────────────────────────────────────────
function avatarFor(role) {
    if (role === 'user') {
        const initial = (t('userLabel') || 'U').trim().charAt(0).toUpperCase();
        return el('div', { class: 'avatar', 'aria-hidden': 'true', text: initial });
    }
    const svg = icon('mark', 'avatar-mark');
    svg.setAttribute('viewBox', '0 0 32 32');
    return el('div', { class: 'avatar', 'aria-hidden': 'true' }, [svg]);
}

// Build a message row. Returns handles to the parts callers fill in.
function addMessage(role, { text = '', createdAt = null, markdown = role === 'assistant' } = {}) {
    removeEmptyState();
    const wrap = el('div', { class: 'bubble-wrap' });
    const meta = el('div', { class: 'bubble-meta' }, [
        el('span', { class: 'bubble-author', text: role === 'user' ? t('userLabel') : t('assistantLabel') }),
        el('time', { class: 'bubble-time', text: timeLabel(createdAt) }),
    ]);
    const bubble = el('div', { class: `bubble${markdown ? ' md' : ''}` });
    if (text) {
        if (markdown) setMarkdown(bubble, text); else bubble.textContent = text;
    }
    wrap.appendChild(meta);
    wrap.appendChild(bubble);
    const row = el('div', { class: `message ${role}` }, [avatarFor(role), wrap]);
    chatContainer.appendChild(row);
    return { row, wrap, bubble, meta };
}

function setStatus(bubble, text) {
    bubble.classList.remove('md');
    bubble.replaceChildren(el('span', { class: 'bubble-status' }, [el('span', { class: 'spinner-dot', 'aria-hidden': 'true' }), text]));
}

function setToolStatus(bubble, tool) {
    const label = t('usingTool', { tool: '\u0000' }).split('\u0000');
    bubble.classList.remove('md');
    bubble.replaceChildren(el('span', { class: 'bubble-status' }, [
        el('span', { class: 'spinner-dot', 'aria-hidden': 'true' }),
        label[0] || '', el('code', { text: tool }), label[1] || '',
    ]));
}

function addToolsLine(wrap, tools) {
    const names = [...new Set(tools)].filter(Boolean);
    if (!names.length) return;
    const parts = t('mcpToolsUsed', { tools: '\u0000' }).split('\u0000');
    const line = el('div', { class: 'bubble-tools' }, [parts[0] || '']);
    names.forEach((n, i) => {
        if (i) line.appendChild(document.createTextNode(', '));
        line.appendChild(el('code', { text: n }));
    });
    if (parts[1]) line.appendChild(document.createTextNode(parts[1]));
    wrap.appendChild(line);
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
export function renderConversation(messages) {
    const rows = Array.isArray(messages) ? messages : [];
    if (!rows.some((m) => m.role === 'user' || (m.role === 'assistant' && m.content))) {
        showEmptyState();
        return;
    }
    chatContainer.replaceChildren();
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
            const parts = addMessage('assistant', { text: m.content, createdAt: m.created_at });
            addToolsLine(parts.wrap, pendingTools);
            addActions(parts.wrap, m.content, { regenerate: false });
            lastAssistant = { parts, tools: pendingTools };
            pendingTools = [];
        }
        // role=tool / system rows are part of the trace, not of the chat.
    });
    if (lastAssistant) {
        const bar = lastAssistant.parts.wrap.querySelector('.bubble-actions');
        if (bar && state.lastUserMessage) bar.appendChild(regenButton());
        addFollowUps(lastAssistant.parts.wrap, lastAssistant.tools);
    }
    scrollToBottom(true);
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
    setStatus(reply.bubble, t('thinking'));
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
        reply.bubble.classList.add('md', 'is-streaming');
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
                break;
            case 'delta':
                answer += data.text || '';
                queueRender();
                break;
            case 'tool_call':
            case 'status': {
                const name = data.name || data.tool;
                if (name) tools.push(name);
                if (!answer && name) setToolStatus(reply.bubble, name);
                agent.handleEvent(kind, data);
                if (kind === 'tool_call') emit('agent:activity');
                break;
            }
            case 'tool_result':
                agent.handleEvent(kind, data);
                if (!answer) setStatus(reply.bubble, t('thinking'));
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
                finishConfirmation(reply, data, tools);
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
            finishInterrupted(reply, answer, tools);
        } else {
            agent.finishTurn({ interrupted: false });
            showError(reply, t('connError'));
        }
    } finally {
        if (controller === myController) controller = null;
        setBusy(false);
        reply.bubble.classList.remove('is-streaming');
        if (state.conversationId) {
            loadConversations();
            agent.refreshContext(state.conversationId);
        }
        if (!isMobile()) userInput.focus();
    }
}

function finishAnswer(reply, text, tools) {
    reply.bubble.classList.remove('is-streaming');
    reply.bubble.classList.add('md');
    setMarkdown(reply.bubble, text || t('noResponse'));
    reply.meta.querySelector('.bubble-time').textContent = timeLabel();
    addToolsLine(reply.wrap, tools);
    addActions(reply.wrap, text || '');
    addFollowUps(reply.wrap, tools);
    scrollToBottom();
}

function finishInterrupted(reply, text, tools) {
    reply.bubble.classList.remove('is-streaming');
    if (text) {
        reply.bubble.classList.add('md');
        setMarkdown(reply.bubble, text);
    } else {
        reply.bubble.replaceChildren();
    }
    reply.wrap.appendChild(el('div', { class: 'bubble-tools bubble-interrupted' }, [icon('alert'), ` ${t('interrupted')}`]));
    addToolsLine(reply.wrap, tools);
    if (text) addActions(reply.wrap, text);
    scrollToBottom();
}

function showError(reply, message) {
    reply.bubble.classList.remove('md', 'is-streaming');
    reply.bubble.classList.add('is-error');
    reply.bubble.replaceChildren(el('span', { class: 'bubble-error' }, [icon('alert'), ` ${message}`]));
    addActions(reply.wrap, message);
    scrollToBottom();
}

// A write tool was requested: the chat says so, the Agent panel holds the card.
function finishConfirmation(reply, data, tools) {
    const pa = data.pending_action || {};
    reply.bubble.classList.remove('is-streaming');
    reply.bubble.classList.add('md');
    setMarkdown(reply.bubble, data.response || pa.summary || t('confirmTitle'));
    addToolsLine(reply.wrap, tools);
    const review = el('button', {
        type: 'button', class: 'btn btn-sm btn-warn review-btn',
        onclick: () => {
            setPanel('agent-panel', true);
            const yes = document.getElementById('pending-confirm');
            if (yes) yes.focus();
        },
    }, [icon('alert'), t('confirmReview')]);
    reply.wrap.appendChild(el('div', { class: 'bubble-confirm' }, [review]));
    agent.handleEvent('confirmation', data);
    agent.showPending(data);
    scrollToBottom();
}

// Outcome of POST /chat/confirm (called from the Agent panel card).
async function decide(confirmed, pa) {
    const res = await api.confirmAction({ token: pa.token, confirmed, lang: lang(), model: state.model || undefined });
    if (res.ok) {
        const d = res.data || {};
        const reply = addMessage('assistant');
        const tools = toolNamesOf(d.function_calls);
        finishAnswer(reply, d.response || (confirmed ? t('confirmedOk') : t('cancelledOk')), tools);
        if (d.usage) agent.setMetrics(d.usage);
        chatContainer.querySelectorAll('.review-btn').forEach((b) => { b.disabled = true; });
        if (state.conversationId) {
            agent.refreshContext(state.conversationId);
            loadConversations();
        }
    }
    return res;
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

    agent.onDecision(decide);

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
