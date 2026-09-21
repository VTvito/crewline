// Crewline UI bootstrap: wires the modules together.
//   storage migration → i18n → theme → panels/drawers → model picker →
//   conversations → chat → Agent panel → help guide / onboarding hint.

import { state, i18n, on, emit } from './state.js';
import {
    migrateLegacyStorage, storage, KEYS, initTheme, reflectTheme, initPanels, initCollapsibles,
    openDialog, closeDialog, setPanel, isMobile,
} from './ui.js';
import { initModelPicker, loadModels } from './modelPicker.js';
import {
    initConversations, loadConversations, openConversation, renderConvList,
} from './conversations.js';
import { initChat, renderConversation, showEmptyState, usePrompt } from './chat.js';
import * as agent from './agentPanel.js';

// 1. One-time migration of the previous brand's localStorage keys (crewline.*).
migrateLegacyStorage();

// 2. Language: translate the static chrome and keep the picker in sync.
const langPicker = document.getElementById('lang-picker');
i18n.applyTranslations();
if (langPicker) {
    langPicker.value = i18n.getLang();
    langPicker.addEventListener('change', () => {
        i18n.setLang(langPicker.value);   // re-applies the data-i18n* attributes
        reflectTheme();
        loadModels();
        renderConvList();
        emit('lang:changed', i18n.getLang());
    });
}

// 3. Theme + layout.
initTheme();
initPanels();
initCollapsibles();

// 4. Help guide (opt-in) + one-time onboarding hint.
const helpModal = document.getElementById('help-modal');
const onboardHint = document.getElementById('onboard-hint');

function dismissHint() {
    if (onboardHint) onboardHint.hidden = true;
    storage.set(KEYS.onboarded, '1');
}

function openHelp() {
    dismissHint();   // opening the guide satisfies the first-visit nudge
    openDialog(helpModal);
}

function closeHelp() { closeDialog(helpModal); }

document.getElementById('help-button').addEventListener('click', openHelp);
document.getElementById('help-modal-close').addEventListener('click', closeHelp);
document.getElementById('help-gotit').addEventListener('click', closeHelp);
document.getElementById('onboard-hint-open').addEventListener('click', openHelp);
document.getElementById('onboard-hint-close').addEventListener('click', dismissHint);
helpModal.querySelectorAll('.help-example').forEach((btn) => {
    btn.addEventListener('click', () => { closeHelp(); usePrompt(btn.dataset.message); });
});
if (onboardHint && storage.get(KEYS.onboarded) !== '1') onboardHint.hidden = false;

// 5. Conversation lifecycle → chat pane + Agent panel.
on('conversation:opened', ({ id, messages }) => {
    renderConversation(messages);
    agent.resetForConversation();
    agent.loadTrace(id);
    agent.refreshContext(id);
    if (isMobile()) setPanel('conv-sidebar', false);
});

on('conversation:new', () => {
    showEmptyState();
    agent.resetForConversation();
    if (isMobile()) setPanel('conv-sidebar', false);
    const input = document.getElementById('user-input');
    if (input && !isMobile()) input.focus();
});

// 6. Modules.
initModelPicker();
initConversations();
initChat();
agent.initAgentPanel();

// 7. Initial content: reopen the last active conversation, else the empty state.
(async () => {
    showEmptyState();
    await loadConversations();          // drops a stale active id
    if (state.conversationId) await openConversation(state.conversationId);
})();
