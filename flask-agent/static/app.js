// Use relative URL to ensure same-origin requests (required for cookies)
const API_BASE_URL = '';  // Empty string means same origin as the page
const chatContainer = document.getElementById('chat-container');
const chatForm = document.getElementById('chat-form');
const userInput = document.getElementById('user-input');
const sendButton = document.getElementById('send-button');
const clearButton = document.getElementById('clear-button');
const langPicker = document.getElementById('lang-picker');
// ── Model picker: a custom combobox (toggle button + panel with search,
//    Free/Paid filters, and a live-filtered list) ─────────────────────────────
const comboToggle  = document.getElementById('combo-toggle');
const comboCurrent = document.getElementById('combo-current');
const comboPanel   = document.getElementById('combo-panel');
const comboSearch  = document.getElementById('combo-search');
const comboList    = document.getElementById('combo-list');
const comboFilters = document.getElementById('combo-filters');
const comboWrap    = document.getElementById('model-combo');

const MODEL_STORAGE_KEY = 'skillmatch.selectedModel';
let allModels = [];        // full catalog from /models
let currentModel = '';     // the id actually sent with /chat
let activeFilter = 'all';  // 'all' | 'free' | 'paid'

// ── Model availability semaphore ─────────────────────────────────────────────
// Free OpenRouter models are often overloaded; a colored dot next to each free
// model shows live availability (green/amber/red). Health is fetched lazily for
// the free models that actually scroll into view, and cached client-side.
let modelHealth = {};              // id -> {state, uptime, latency, reason}
let providerIsOpenRouter = false;  // semaphore only applies to OpenRouter
const _healthPending = new Set();  // free ids seen but not yet requested
let _healthTimer = null;           // debounce handle for batched requests

// ── Conversation history ─────────────────────────────────────────────────────
// Past chats are persisted server-side (SQLite) and listed in the sidebar. The
// active conversation id is sent with every /chat call and remembered locally so
// a reload reopens the same chat. Switching conversations only re-renders the UI;
// the LLM still receives just the bounded recent window (cost stays flat).
const convList       = document.getElementById('conv-list');
const convEmptyHint  = document.getElementById('conv-empty-hint');
const newConvButton  = document.getElementById('new-conv-button');
const ACTIVE_CONV_KEY = 'skillmatch.activeConversation';
let conversations = [];                                              // sidebar rows
let currentConversationId = localStorage.getItem(ACTIVE_CONV_KEY) || null;
let welcomeHTML = '';  // cached empty-state markup (welcome bubble + example chips)

function isFree(m) {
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

function setCurrent(id) {
    currentModel = id;
    if (comboCurrent) comboCurrent.textContent = id || t('modelDefault');
    if (id) localStorage.setItem(MODEL_STORAGE_KEY, id);
    updateToggleDot();
}

// ── Availability semaphore helpers ───────────────────────────────────────────
function healthTooltip(h) {
    if (!h) return t('healthUnknown');
    const label = { ok: t('healthOk'), degraded: t('healthDegraded'), down: t('healthDown') }[h.state]
        || t('healthUnknown');
    return (h.uptime != null) ? `${label} · ${t('healthUptime', { uptime: h.uptime })}` : label;
}

// Build the colored dot for a model row. Paid models are shown green ("reliable")
// without any network call; free models start 'unknown' until their health loads.
function makeStatusDot(id, paid) {
    const dot = document.createElement('span');
    dot.className = 'ci-status';
    dot.setAttribute('data-health-id', id);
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

// Merge fetched health into the cache and recolor any dots already on screen.
function applyHealth(map) {
    Object.assign(modelHealth, map);
    Object.keys(map).forEach(id => {
        const h = map[id];
        document.querySelectorAll(`[data-health-id="${id}"]`).forEach(dot => {
            dot.className = 'ci-status s-' + (h.state || 'unknown');
            dot.title = healthTooltip(h);
        });
    });
    updateToggleDot();
}

async function requestHealth(ids) {
    if (!providerIsOpenRouter || !ids || !ids.length) return;
    try {
        const resp = await fetch(`${API_BASE_URL}/model_health`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            body: JSON.stringify({ ids })
        });
        if (!resp.ok) return;
        applyHealth(await resp.json());
    } catch (e) {
        // Silent: dots simply stay 'unknown' if availability can't be fetched.
    }
}

// Lazily fetch health for free models as their rows scroll into the panel,
// batching ids with a short debounce so we never probe the whole catalog.
const healthObserver = ('IntersectionObserver' in window) ? new IntersectionObserver((entries) => {
    entries.forEach(e => {
        if (!e.isIntersecting) return;
        const id = e.target.getAttribute('data-model-id');
        healthObserver.unobserve(e.target);
        if (id && providerIsOpenRouter && !modelHealth[id]) _healthPending.add(id);
    });
    if (_healthPending.size) {
        clearTimeout(_healthTimer);
        _healthTimer = setTimeout(() => {
            const ids = [..._healthPending];
            _healthPending.clear();
            requestHealth(ids);
        }, 150);
    }
}, { root: comboList, threshold: 0.1 }) : null;

// Reflect the selected free model's availability on the closed toggle button.
function updateToggleDot() {
    if (!comboToggle) return;
    let dot = document.getElementById('toggle-status');
    const m = allModels.find(x => x.id === currentModel);
    if (!m || !isFree(m) || !providerIsOpenRouter) {
        if (dot) dot.remove();
        return;
    }
    if (!dot) {
        dot = document.createElement('span');
        dot.id = 'toggle-status';
        comboToggle.insertBefore(dot, comboToggle.firstChild);
    }
    const h = modelHealth[currentModel];
    dot.className = 'ci-status s-' + (h ? h.state : 'unknown');
    dot.title = h ? healthTooltip(h) : t('healthUnknown');
    if (!h) requestHealth([currentModel]);
}

function filteredModels() {
    const q = comboSearch ? comboSearch.value.trim().toLowerCase() : '';
    return allModels.filter(m => {
        if (activeFilter === 'free' && !isFree(m)) return false;
        if (activeFilter === 'paid' && isFree(m)) return false;
        if (q && !(m.id.toLowerCase().includes(q) || (m.name && m.name.toLowerCase().includes(q)))) return false;
        return true;
    });
}

function renderList() {
    if (!comboList) return;
    const list = filteredModels();
    comboList.innerHTML = '';
    if (!list.length) {
        const li = document.createElement('li');
        li.className = 'combo-empty';
        li.textContent = t('noModelsMatch');
        comboList.appendChild(li);
        return;
    }
    list.forEach(m => {
        const free = isFree(m);
        const li = document.createElement('li');
        li.className = 'combo-item' + (m.id === currentModel ? ' selected' : '');
        li.setAttribute('role', 'option');
        li.setAttribute('data-model-id', m.id);

        // Availability dot (green/amber/red for free, green "reliable" for paid).
        li.appendChild(makeStatusDot(m.id, !free));

        const body = document.createElement('div');
        body.className = 'ci-body';

        const idEl = document.createElement('div');
        idEl.className = 'ci-id';
        idEl.textContent = m.id;

        const meta = document.createElement('div');
        meta.className = 'ci-meta';
        if (free) {
            const badge = document.createElement('span');
            badge.className = 'ci-free';
            badge.textContent = 'FREE';
            meta.appendChild(badge);
            const rest = metaText(m);
            if (rest) meta.appendChild(document.createTextNode(' · ' + rest));
        } else {
            meta.textContent = metaText(m);
        }

        body.appendChild(idEl);
        body.appendChild(meta);
        li.appendChild(body);
        li.addEventListener('click', () => { setCurrent(m.id); closePanel(); });
        comboList.appendChild(li);

        // Lazily load availability for free models that scroll into view.
        if (free && healthObserver && providerIsOpenRouter && !modelHealth[m.id]) {
            healthObserver.observe(li);
        }
    });
}

function openPanel() {
    if (!comboPanel) return;
    comboPanel.hidden = false;
    comboToggle.setAttribute('aria-expanded', 'true');
    if (comboSearch) { comboSearch.value = ''; }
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
async function loadModels() {
    if (!comboToggle) return;
    try {
        const response = await fetch(`${API_BASE_URL}/models`, { credentials: 'include' });
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const data = await response.json();
        allModels = Array.isArray(data.models) ? data.models : [];
        providerIsOpenRouter = (data.provider === 'openrouter');
        const ids = new Set(allModels.map(m => m.id));
        const saved = localStorage.getItem(MODEL_STORAGE_KEY);
        setCurrent((saved && ids.has(saved)) ? saved : (data.default || (allModels[0] && allModels[0].id) || ''));
        const count = data.count || allModels.length;
        if (comboSearch) comboSearch.placeholder = t('comboSearchCount', { count });
        if (comboToggle) comboToggle.title = t('modelsCountTitle', { count, provider: data.provider || 'unknown' }) + (data.live ? t('liveCatalogSuffix') : '');
    } catch (error) {
        console.error('Failed to load models:', error);
        if (comboCurrent) comboCurrent.textContent = t('modelDefault');
    }
}

if (comboToggle) comboToggle.addEventListener('click', (e) => { e.stopPropagation(); togglePanel(); });
if (comboSearch) comboSearch.addEventListener('input', renderList);
if (comboSearch) comboSearch.addEventListener('keydown', (e) => { if (e.key === 'Escape') { closePanel(); comboToggle.focus(); } });
if (comboFilters) comboFilters.addEventListener('click', (e) => {
    const btn = e.target.closest('.combo-filter');
    if (!btn) return;
    activeFilter = btn.dataset.filter;
    comboFilters.querySelectorAll('.combo-filter').forEach(b => b.classList.toggle('active', b === btn));
    renderList();
});
// Close when clicking outside the picker.
document.addEventListener('click', (e) => {
    if (comboPanel && !comboPanel.hidden && comboWrap && !comboWrap.contains(e.target)) closePanel();
});

// Switch the whole UI language on the fly: persist the choice, re-translate the
// static chrome, then reload the model picker so its dynamic placeholder/title
// pick up the new language too. Existing chat bubbles stay as they were written.
if (langPicker) {
    langPicker.addEventListener('change', () => {
        setLang(langPicker.value);
        loadModels();
    });
}

// ── Help / onboarding ────────────────────────────────────────────────────────
// A "?" header button opens an opt-in guide (capability cards + clickable example
// prompts + tips). A one-time hint nudges first-time visitors toward it. Both are
// non-invasive: the guide is on-demand and the hint never returns once dismissed.
const helpButton    = document.getElementById('help-button');
const helpModal     = document.getElementById('help-modal');
const helpModalCard = helpModal ? helpModal.querySelector('.help-modal') : null;
const helpClose     = document.getElementById('help-modal-close');
const helpGotIt     = document.getElementById('help-gotit');
const onboardHint   = document.getElementById('onboard-hint');
const onboardOpen   = document.getElementById('onboard-hint-open');
const onboardClose  = document.getElementById('onboard-hint-close');
const ONBOARDED_KEY = 'skillmatch.onboarded';
let _lastFocusBeforeHelp = null;

// Shared by the empty-state chips and the guide examples: drop the prompt into the
// input, focus it (ready to send), and close the guide if it was the entry point.
function usePrompt(msg) {
    if (!msg) return;
    userInput.value = msg;
    closeHelp();
    userInput.focus();
}

function openHelp() {
    if (!helpModal) return;
    dismissHint();  // opening the guide satisfies the first-visit nudge
    _lastFocusBeforeHelp = document.activeElement;
    helpModal.hidden = false;
    if (helpModalCard) helpModalCard.focus();
}

function closeHelp() {
    if (!helpModal || helpModal.hidden) return;
    helpModal.hidden = true;
    if (_lastFocusBeforeHelp && document.contains(_lastFocusBeforeHelp)) {
        _lastFocusBeforeHelp.focus();
    }
    _lastFocusBeforeHelp = null;
}

// Persist that the user has seen the nudge so it never shows again.
function dismissHint() {
    if (onboardHint) onboardHint.hidden = true;
    try { localStorage.setItem(ONBOARDED_KEY, '1'); } catch (e) { /* ignore */ }
}

function maybeShowHint() {
    if (!onboardHint) return;
    let seen = false;
    try { seen = localStorage.getItem(ONBOARDED_KEY) === '1'; } catch (e) { seen = true; }
    if (!seen) onboardHint.hidden = false;
}

if (helpButton) helpButton.addEventListener('click', openHelp);
if (helpClose) helpClose.addEventListener('click', closeHelp);
if (helpGotIt) helpGotIt.addEventListener('click', closeHelp);
if (onboardOpen) onboardOpen.addEventListener('click', openHelp);
if (onboardClose) onboardClose.addEventListener('click', dismissHint);
// Close on backdrop click (but not when clicking inside the dialog card).
if (helpModal) helpModal.addEventListener('click', (e) => { if (e.target === helpModal) closeHelp(); });
// ESC closes the guide.
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && helpModal && !helpModal.hidden) closeHelp(); });
// Guide example buttons reuse the chip behavior.
document.querySelectorAll('.help-example').forEach(btn => {
    btn.addEventListener('click', () => usePrompt(btn.dataset.message));
});

// ── Conversation sidebar logic ───────────────────────────────────────────────
// (Re)attach click handlers to the example chips. Needed because the empty state
// is restored by replacing chatContainer's innerHTML, which discards old nodes.
function bindExamples() {
    document.querySelectorAll('.example-btn').forEach(btn => {
        btn.addEventListener('click', () => usePrompt(btn.dataset.message));
    });
}

function hideExamples() {
    const ex = document.getElementById('examples');
    if (ex) ex.style.display = 'none';
}

// Restore the welcome bubble + example chips (a brand-new / empty conversation).
function showEmptyState() {
    chatContainer.innerHTML = welcomeHTML;
    applyTranslations();  // fill data-i18n in the freshly inserted markup
    bindExamples();
}

// Render a full conversation's messages into the chat pane.
function renderMessages(messages) {
    if (!messages || !messages.length) { showEmptyState(); return; }
    chatContainer.innerHTML = '';
    messages.forEach(m => addMessage(m.content, m.role === 'user' ? 'user' : 'assistant'));
}

function setActiveConversation(id) {
    currentConversationId = id || null;
    if (id) localStorage.setItem(ACTIVE_CONV_KEY, id);
    else localStorage.removeItem(ACTIVE_CONV_KEY);
}

function renderConvList() {
    if (!convList) return;
    convList.innerHTML = '';
    if (convEmptyHint) convEmptyHint.hidden = conversations.length > 0;
    conversations.forEach(c => {
        const li = document.createElement('li');
        li.className = 'conv-item' + (c.id === currentConversationId ? ' active' : '');
        li.setAttribute('data-conv-id', c.id);

        const title = document.createElement('span');
        title.className = 'conv-item-title';
        title.textContent = c.title || t('convUntitled');
        title.addEventListener('click', () => openConversation(c.id));
        li.appendChild(title);

        const actions = document.createElement('span');
        actions.className = 'conv-item-actions';
        const renameBtn = document.createElement('button');
        renameBtn.type = 'button';
        renameBtn.className = 'conv-action';
        renameBtn.textContent = '✏️';
        renameBtn.title = t('convRename');
        renameBtn.setAttribute('aria-label', t('convRename'));
        renameBtn.addEventListener('click', (e) => { e.stopPropagation(); renameConversation(c); });
        const delBtn = document.createElement('button');
        delBtn.type = 'button';
        delBtn.className = 'conv-action';
        delBtn.textContent = '🗑️';
        delBtn.title = t('convDelete');
        delBtn.setAttribute('aria-label', t('convDelete'));
        delBtn.addEventListener('click', (e) => { e.stopPropagation(); deleteConversation(c); });
        actions.appendChild(renameBtn);
        actions.appendChild(delBtn);
        li.appendChild(actions);
        convList.appendChild(li);
    });
}

async function loadConversations() {
    try {
        const resp = await fetch(`${API_BASE_URL}/conversations`, { credentials: 'include' });
        if (!resp.ok) return;
        const data = await resp.json();
        conversations = Array.isArray(data.conversations) ? data.conversations : [];
        // Drop a stale active id (e.g. the conversation was deleted elsewhere).
        if (currentConversationId && !conversations.some(c => c.id === currentConversationId)) {
            setActiveConversation(null);
        }
        renderConvList();
    } catch (e) {
        // Sidebar simply stays as-is if the list can't be fetched.
    }
}

async function openConversation(id) {
    if (!id) return;
    try {
        const resp = await fetch(`${API_BASE_URL}/conversations/${id}/messages`, { credentials: 'include' });
        if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
        const data = await resp.json();
        setActiveConversation(id);
        renderMessages(data.messages);
        renderConvList();  // refresh the active highlight
    } catch (e) {
        addMessage(t('convLoadError'), 'assistant');
    }
}

// Start a fresh chat. We DON'T pre-create a server-side conversation here (that
// would leave empty rows in the sidebar if clicked repeatedly); instead we clear
// the active id and let the next /chat lazily create the conversation and return
// its id. POST /conversations still exists for API/explicit use.
async function startNewConversation() {
    setActiveConversation(null);
    showEmptyState();
    await loadConversations();  // de-highlight the previously active row
    userInput.focus();
}

async function renameConversation(c) {
    const next = prompt(t('convRenamePrompt'), c.title || '');
    if (next === null) return;
    const title = next.trim();
    if (!title) return;
    try {
        const resp = await fetch(`${API_BASE_URL}/conversations/${c.id}`, {
            method: 'PATCH',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            body: JSON.stringify({ title })
        });
        if (resp.ok) await loadConversations();
    } catch (e) { /* ignore */ }
}

async function deleteConversation(c) {
    if (!confirm(t('convDeleteConfirm'))) return;
    try {
        const resp = await fetch(`${API_BASE_URL}/conversations/${c.id}`, {
            method: 'DELETE',
            credentials: 'include'
        });
        if (resp.ok) {
            if (c.id === currentConversationId) { setActiveConversation(null); showEmptyState(); }
            await loadConversations();
        }
    } catch (e) { /* ignore */ }
}

if (newConvButton) newConvButton.addEventListener('click', startNewConversation);

document.addEventListener('DOMContentLoaded', () => {
    welcomeHTML = chatContainer.innerHTML;  // cache the empty-state markup
    bindExamples();
    if (langPicker) langPicker.value = getLang();
    applyTranslations();  // fill static markup for the active language
    loadModels();
    // Populate the sidebar, then reopen the last active conversation if it survives.
    loadConversations().then(() => {
        if (currentConversationId) openConversation(currentConversationId);
    });
    maybeShowHint();  // first-visit nudge toward the guide (once, then never again)
    userInput.focus();
});

// "New conversation" button: history is now persistent, so this no longer wipes
// anything — it just starts a fresh conversation (the previous one stays in the
// sidebar) and clears the chat pane.
clearButton.addEventListener('click', async () => {
    clearButton.disabled = true;
    clearButton.textContent = t('resetting');
    try {
        await startNewConversation();
    } finally {
        clearButton.disabled = false;
        clearButton.textContent = t('clearBtn');
    }
});

chatForm.addEventListener('submit', async (e) => {
    e.preventDefault();
    
    // Prevent multiple submissions
    if (sendButton.disabled) return;
    
    const message = userInput.value.trim();
    if (!message) return;
    
    addMessage(message, 'user');
    userInput.value = '';
    hideExamples();
    
    // Disable immediately
    sendButton.disabled = true;
    userInput.disabled = true;
    sendButton.textContent = '⏳';
    
    const loadingId = addMessage(t('processing'), 'assistant', true);

    try {
        // Stream the turn over SSE so the answer renders token-by-token.
        const selectedModel = currentModel || undefined;
        const response = await fetch(`${API_BASE_URL}/chat/stream`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',  // CRITICAL: Send cookies for session persistence
            body: JSON.stringify({
                message,
                model: selectedModel,
                lang: getLang(),
                conversation_id: currentConversationId || undefined
            })
        });

        const ctype = response.headers.get('Content-Type') || '';

        // Non-streaming fallback (validation errors, /compact): plain JSON.
        if (!ctype.includes('text/event-stream')) {
            let data = {};
            try { data = await response.json(); } catch (e) {}
            removeLoadingMessage(loadingId);
            if (!response.ok) {
                addMessage(data.response || `❌ ${data.error || t('serverError', { status: response.status })}`, 'assistant');
                return;
            }
            if (data.conversation_id) { setActiveConversation(data.conversation_id); loadConversations(); }
            addMessage(data.response || t('noResponse'), 'assistant');
            return;
        }

        // Streaming path: parse SSE frames and update one assistant bubble live.
        removeLoadingMessage(loadingId);
        const msgId = addMessage('…', 'assistant');
        const contentEl = document.getElementById(msgId).querySelector('.message-content');
        let acc = '', toolNames = [], confirmation = null, finalData = null;

        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';

        while (true) {
            const { value, done } = await reader.read();
            if (done) break;
            buffer += decoder.decode(value, { stream: true });
            let sep;
            while ((sep = buffer.indexOf('\n\n')) !== -1) {
                const raw = buffer.slice(0, sep);
                buffer = buffer.slice(sep + 2);
                let ev = 'message', dataStr = '';
                raw.split('\n').forEach(line => {
                    if (line.startsWith('event:')) ev = line.slice(6).trim();
                    else if (line.startsWith('data:')) dataStr += line.slice(5).trim();
                });
                let payload = {};
                try { payload = dataStr ? JSON.parse(dataStr) : {}; } catch (e) {}

                if (ev === 'delta') {
                    acc += payload.text || '';
                    contentEl.textContent = acc;
                    contentEl.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
                } else if (ev === 'status') {
                    if (!acc) contentEl.textContent = `⚙️ ${payload.tool}…`;
                } else if (ev === 'tools') {
                    toolNames = toolNames.concat(payload.tools || []);
                    if (!acc) contentEl.textContent = `⚙️ ${toolNames.join(', ')}…`;
                } else if (ev === 'confirmation') {
                    confirmation = payload;
                } else if (ev === 'error') {
                    contentEl.textContent = payload.response || `❌ ${payload.error || t('serverError', { status: 0 })}`;
                } else if (ev === 'done') {
                    finalData = payload;
                }
            }
        }

        // HITL: a mutating tool needs explicit confirmation before it runs.
        if (confirmation) {
            if (confirmation.conversation_id) setActiveConversation(confirmation.conversation_id);
            contentEl.textContent = confirmation.response || acc || '';
            renderConfirmation(confirmation);
            return;
        }

        if (finalData) {
            if (!acc && finalData.response) contentEl.textContent = finalData.response;
            const fcalls = (finalData.function_calls || []).map(fc => fc.function || fc.name);
            if (fcalls.length) {
                const badge = document.createElement('div');
                badge.className = 'mcp-tools';
                badge.textContent = t('mcpToolsUsed', { tools: fcalls.join(', ') });
                document.getElementById(msgId).appendChild(badge);
            }
            if (finalData.conversation_id) { setActiveConversation(finalData.conversation_id); loadConversations(); }
        } else if (!acc) {
            contentEl.textContent = t('noResponse');
        }
    } catch (error) {
        removeLoadingMessage(loadingId);
        addMessage(t('connError'), 'assistant');
    } finally {
        sendButton.disabled = false;
        sendButton.textContent = t('sendBtn');
        userInput.disabled = false;
        userInput.focus();
    }
});

// Render an inline confirm/cancel card for a pending mutating action (HITL).
function renderConfirmation(data) {
    const action = data.pending_action || {};
    const card = document.createElement('div');
    card.className = 'message assistant confirm-card';
    const cardId = `confirm-${Date.now()}-${Math.random().toString(36).substr(2, 6)}`;
    card.id = cardId;

    const title = document.createElement('div');
    title.className = 'confirm-title';
    title.textContent = t('confirmTitle');
    card.appendChild(title);

    const summary = document.createElement('div');
    summary.className = 'confirm-summary';
    summary.textContent = action.summary || '';
    card.appendChild(summary);

    const note = document.createElement('div');
    note.className = 'confirm-note';
    note.textContent = t('confirmSimNote');
    card.appendChild(note);

    const actions = document.createElement('div');
    actions.className = 'confirm-actions';
    const yes = document.createElement('button');
    yes.className = 'confirm-yes';
    yes.textContent = t('confirmYes');
    const no = document.createElement('button');
    no.className = 'confirm-no';
    no.textContent = t('confirmNo');
    actions.appendChild(yes);
    actions.appendChild(no);
    card.appendChild(actions);

    chatContainer.appendChild(card);
    setTimeout(() => card.scrollIntoView({ behavior: 'smooth', block: 'nearest' }), 100);

    const lock = () => { yes.disabled = true; no.disabled = true; };
    yes.addEventListener('click', () => { lock(); submitConfirmation(true, data, cardId); });
    no.addEventListener('click', () => { lock(); submitConfirmation(false, data, cardId); });
}

// Send the user's decision (confirm/cancel) to /chat/confirm and render the outcome.
async function submitConfirmation(confirmed, data, cardId) {
    const card = document.getElementById(cardId);
    if (card) card.remove();
    const loadingId = addMessage(t('processing'), 'assistant', true);
    try {
        const response = await fetch(`${API_BASE_URL}/chat/confirm`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            body: JSON.stringify({
                confirmed,
                action: data.pending_action,
                user_message: data.user_message,
                conversation_id: data.conversation_id,
                model: currentModel || undefined,
                lang: getLang()
            })
        });
        let res = {};
        try { res = await response.json(); } catch (e) { res = {}; }
        removeLoadingMessage(loadingId);
        if (!response.ok) {
            addMessage(`❌ ${res.error || t('serverError', { status: response.status })}`, 'assistant');
            return;
        }
        const fcalls = res.function_calls ? res.function_calls.map(fc => fc.function || fc.name) : [];
        addMessage(res.response || t('noResponse'), 'assistant', false, fcalls);
        if (res.conversation_id) {
            setActiveConversation(res.conversation_id);
            loadConversations();
        }
    } catch (e) {
        removeLoadingMessage(loadingId);
        addMessage(t('connError'), 'assistant');
    }
}

function removeLoadingMessage(loadingId) {
    // Try multiple times with increasing delays to ensure removal
    const attempts = [0, 10, 50, 100];
    
    attempts.forEach(delay => {
        setTimeout(() => {
            const loadingElement = document.getElementById(loadingId);
            if (loadingElement && loadingElement.parentNode) {
                loadingElement.remove();
                console.log(`✅ Loading message removed after ${delay}ms:`, loadingId);
            }
        }, delay);
    });
}

function addMessage(text, sender, isLoading = false, functionCalls = []) {
    const messageId = `msg-${Date.now()}-${Math.random().toString(36).substr(2, 9)}`;
    const messageDiv = document.createElement('div');
    messageDiv.className = `message ${sender}`;
    messageDiv.id = messageId;
    
    // For assistant messages, add a header with an icon
    if (sender === 'assistant') {
        const assistantHeader = document.createElement('div');
        assistantHeader.className = 'assistant-header';
        
        const assistantIcon = document.createElement('span');
        assistantIcon.className = 'assistant-icon';
        assistantIcon.textContent = '🤖';
        
        const assistantLabel = document.createElement('span');
        assistantLabel.className = 'assistant-label';
        assistantLabel.textContent = t('assistantLabel');
        
        assistantHeader.appendChild(assistantIcon);
        assistantHeader.appendChild(assistantLabel);
        messageDiv.appendChild(assistantHeader);
    }
    
    const content = document.createElement('div');
    content.className = 'message-content';
    if (isLoading) content.classList.add('loading');
    content.textContent = text;
    
    messageDiv.appendChild(content);
    
    // Add MCP Tools badge if present (joined with commas)
    if (functionCalls && functionCalls.length > 0) {
        const mcpBadge = document.createElement('div');
        mcpBadge.className = 'mcp-tools';
        mcpBadge.textContent = t('mcpToolsUsed', { tools: functionCalls.join(', ') });
        messageDiv.appendChild(mcpBadge);
    }
    
    chatContainer.appendChild(messageDiv);
    
    // Scroll to the new message
    setTimeout(() => {
        messageDiv.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }, 100);
    
    return messageId;
}
