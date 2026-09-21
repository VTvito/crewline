// Conversations sidebar: list grouped by date, search, rename/delete through
// in-app dialogs. Past chats are persisted server-side (SQLite); the active id
// is remembered locally so a reload reopens the same chat.

import { api } from './api.js';
import { state, t, emit } from './state.js';
import { el, icon, storage, KEYS, promptDialog, confirmDialog, toast } from './ui.js';

const groupsEl   = document.getElementById('conv-groups');
const emptyHint  = document.getElementById('conv-empty-hint');
const searchEl   = document.getElementById('conv-search');
const newButton  = document.getElementById('new-conv-button');

let conversations = [];

export function getActiveConversationId() { return state.conversationId; }

export function setActiveConversation(id) {
    const changed = (state.conversationId || null) !== (id || null);
    state.conversationId = id || null;
    if (id) storage.set(KEYS.activeConv, id); else storage.remove(KEYS.activeConv);
    highlightActive();
    if (changed) emit('conversation:changed', state.conversationId);
}

function highlightActive() {
    if (!groupsEl) return;
    groupsEl.querySelectorAll('.conv-item').forEach((li) => {
        const active = li.dataset.convId === state.conversationId;
        li.classList.toggle('active', active);
        if (active) li.setAttribute('aria-current', 'page'); else li.removeAttribute('aria-current');
    });
}

function groupKey(iso) {
    const d = new Date(iso || '');
    if (isNaN(d.getTime())) return 'groupOlder';
    const now = new Date();
    const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    const diffDays = Math.floor((startOfToday - new Date(d.getFullYear(), d.getMonth(), d.getDate())) / 86400000);
    if (diffDays <= 0) return 'groupToday';
    if (diffDays === 1) return 'groupYesterday';
    if (diffDays < 7) return 'groupWeek';
    if (diffDays < 30) return 'groupMonth';
    return 'groupOlder';
}

const GROUP_ORDER = ['groupToday', 'groupYesterday', 'groupWeek', 'groupMonth', 'groupOlder'];

export function renderConvList() {
    if (!groupsEl) return;
    const q = searchEl ? searchEl.value.trim().toLowerCase() : '';
    const rows = conversations.filter((c) => !q || (c.title || t('convUntitled')).toLowerCase().includes(q));
    groupsEl.replaceChildren();
    if (emptyHint) {
        emptyHint.hidden = rows.length > 0;
        emptyHint.textContent = conversations.length ? t('convNoMatch') : t('convEmpty');
    }
    const groups = new Map();
    rows.forEach((c) => {
        const key = groupKey(c.updated_at || c.created_at);
        if (!groups.has(key)) groups.set(key, []);
        groups.get(key).push(c);
    });
    GROUP_ORDER.forEach((key) => {
        const items = groups.get(key);
        if (!items) return;
        groupsEl.appendChild(el('div', { class: 'conv-group-title', text: t(key) }));
        const ul = el('ul', { class: 'conv-list' });
        items.forEach((c) => ul.appendChild(renderRow(c)));
        groupsEl.appendChild(ul);
    });
    highlightActive();
}

function renderRow(c) {
    const title = c.title || t('convUntitled');
    const li = el('li', { class: 'conv-item', 'data-conv-id': c.id });
    li.appendChild(el('button', {
        type: 'button', class: 'conv-item-title', text: title, title,
        onclick: () => openConversation(c.id),
    }));
    const actions = el('span', { class: 'conv-item-actions' });
    actions.appendChild(el('button', {
        type: 'button', class: 'icon-btn', title: t('convRename'), 'aria-label': `${t('convRename')}: ${title}`,
        onclick: (e) => { e.stopPropagation(); renameConversation(c); },
    }, [icon('edit')]));
    actions.appendChild(el('button', {
        type: 'button', class: 'icon-btn', title: t('convDelete'), 'aria-label': `${t('convDelete')}: ${title}`,
        onclick: (e) => { e.stopPropagation(); deleteConversation(c); },
    }, [icon('trash')]));
    li.appendChild(actions);
    return li;
}

export async function loadConversations() {
    try {
        const r = await api.listConversations();
        if (!r.ok) return;
        conversations = Array.isArray(r.data.conversations) ? r.data.conversations : [];
        // Drop a stale active id (e.g. the conversation was deleted elsewhere).
        if (state.conversationId && !conversations.some((c) => c.id === state.conversationId)) {
            setActiveConversation(null);
        }
        renderConvList();
    } catch (e) { /* sidebar simply stays as-is */ }
}

export async function openConversation(id) {
    if (!id) return;
    try {
        const r = await api.getMessages(id);
        if (!r.ok) throw new Error(`HTTP ${r.status}`);
        setActiveConversation(id);
        emit('conversation:opened', { id, messages: r.data.messages || [] });
    } catch (e) {
        toast(t('convLoadError'), 'error');
    }
}

// Start a fresh chat. We DON'T pre-create a server-side conversation here (that
// would leave empty rows in the sidebar if clicked repeatedly); the next /chat
// lazily creates the conversation and returns its id.
export async function startNewConversation() {
    setActiveConversation(null);
    emit('conversation:new');
    await loadConversations();
}

async function renameConversation(c) {
    const title = await promptDialog({ title: t('convRenameTitle'), label: t('convRenameLabel'), value: c.title || '' });
    if (!title) return;
    try {
        const r = await api.renameConversation(c.id, title);
        if (r.ok) await loadConversations();
    } catch (e) { /* ignore */ }
}

async function deleteConversation(c) {
    const ok = await confirmDialog({ title: t('convDeleteTitle'), text: t('convDeleteConfirm'), okLabel: t('convDelete') });
    if (!ok) return;
    try {
        const r = await api.deleteConversation(c.id);
        if (r.ok) {
            if (c.id === state.conversationId) { setActiveConversation(null); emit('conversation:new'); }
            await loadConversations();
        }
    } catch (e) { /* ignore */ }
}

export function initConversations() {
    state.conversationId = storage.get(KEYS.activeConv) || null;
    if (newButton) newButton.addEventListener('click', startNewConversation);
    if (searchEl) searchEl.addEventListener('input', renderConvList);
}
