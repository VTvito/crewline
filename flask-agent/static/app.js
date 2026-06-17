// Use relative URL to ensure same-origin requests (required for cookies)
const API_BASE_URL = '';  // Empty string means same origin as the page
const chatContainer = document.getElementById('chat-container');
const chatForm = document.getElementById('chat-form');
const userInput = document.getElementById('user-input');
const sendButton = document.getElementById('send-button');
const clearButton = document.getElementById('clear-button');
const examplesContainer = document.getElementById('examples');
const modelSelect = document.getElementById('model-select');
const modelOptions = document.getElementById('model-options');

const MODEL_STORAGE_KEY = 'skillmatch.selectedModel';
let knownModelIds = new Set();

// Format a per-million-tokens price from OpenRouter's per-token string.
function fmtPrice(perToken) {
    const n = parseFloat(perToken);
    if (!isFinite(n) || n <= 0) return null;
    return `$${(n * 1e6).toFixed(2)}/Mtok`;
}

// Build a human-friendly label for a model option (name + context + pricing).
function modelLabel(m) {
    const parts = [m.name || m.id];
    if (m.context_length) parts.push(`${Math.round(m.context_length / 1000)}k ctx`);
    const pin = fmtPrice(m.prompt_price), pout = fmtPrice(m.completion_price);
    if (pin && pout) parts.push(`${pin} in / ${pout} out`);
    return parts.join(' · ');
}

// Load the available models from the backend and populate the searchable picker.
// The choice is persisted in localStorage and sent with every /chat request.
async function loadModels() {
    if (!modelSelect || !modelOptions) return;
    try {
        const response = await fetch(`${API_BASE_URL}/models`, { credentials: 'include' });
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const data = await response.json();
        const models = Array.isArray(data.models) ? data.models : [];
        knownModelIds = new Set(models.map(m => m.id));

        const saved = localStorage.getItem(MODEL_STORAGE_KEY);
        const selected = (saved && knownModelIds.has(saved)) ? saved : (data.default || (models[0] && models[0].id) || '');

        modelOptions.innerHTML = '';
        models.forEach(m => {
            const opt = document.createElement('option');
            opt.value = m.id;             // what gets submitted
            opt.label = modelLabel(m);    // shown in the dropdown (where supported)
            modelOptions.appendChild(opt);
        });
        modelSelect.value = selected;
        modelSelect.placeholder = data.live ? `Search ${data.count} models…` : 'Choose a model…';
        modelSelect.title = `Provider: ${data.provider || 'unknown'}${data.live ? ' (live catalog)' : ''}`;
    } catch (error) {
        console.error('Failed to load models:', error);
        modelSelect.placeholder = '(default model)';
    }
}

// Persist the chosen model so it survives reloads. Only persist known ids so a
// half-typed search string isn't saved as the selection.
if (modelSelect) {
    modelSelect.addEventListener('change', () => {
        const v = modelSelect.value.trim();
        if (v && (knownModelIds.size === 0 || knownModelIds.has(v))) {
            localStorage.setItem(MODEL_STORAGE_KEY, v);
        }
    });
}

document.addEventListener('DOMContentLoaded', () => {
    const examples = document.querySelectorAll('.example-btn');
    examples.forEach(btn => {
        btn.addEventListener('click', () => {
            userInput.value = btn.dataset.message;
            userInput.focus();
        });
    });
    loadModels();
    userInput.focus();
});

// Clear conversation handler
clearButton.addEventListener('click', async () => {
    if (!confirm('Reset the conversation and start over?')) {
        return;
    }
    
    clearButton.disabled = true;
    clearButton.textContent = '⏳ Resetting...';
    
    try {
        const response = await fetch(`${API_BASE_URL}/clear`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include'  // CRITICAL: Send cookies for session persistence
        });
        const data = await response.json();
        
        if (data.success) {
            // Clear UI messages (keep only initial assistant message)
            const messages = chatContainer.querySelectorAll('.message');
            messages.forEach((msg, index) => {
                if (index > 0) msg.remove(); // Keep first message
            });
            
            // Show examples again
            if (examplesContainer) examplesContainer.style.display = 'flex';
            
            // Show success notification
            addMessage(`✅ ${data.message} (${data.cleared_messages} messages cleared)`, 'assistant');
            
            console.log('🗑️ Conversation cleared successfully');
        } else {
            addMessage('❌ Error resetting the conversation', 'assistant');
        }
    } catch (error) {
        console.error('Clear error:', error);
        addMessage('❌ Connection error during reset', 'assistant');
    } finally {
        clearButton.disabled = false;
        clearButton.textContent = '🔄 New Conversation';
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
    if (examplesContainer) examplesContainer.style.display = 'none';
    
    // Disable immediately
    sendButton.disabled = true;
    userInput.disabled = true;
    sendButton.textContent = '⏳';
    
    const loadingId = addMessage('⏳ Processing...', 'assistant', true);
    
    try {
        // Only send a model the backend knows about; otherwise let it use the
        // default (avoids sending a half-typed search string).
        const typed = modelSelect ? modelSelect.value.trim() : '';
        const selectedModel = (typed && (knownModelIds.size === 0 || knownModelIds.has(typed))) ? typed : undefined;
        const response = await fetch(`${API_BASE_URL}/chat`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',  // CRITICAL: Send cookies for session persistence
            body: JSON.stringify({ message, model: selectedModel })
        });

        // Parse the body defensively: error responses may be non-JSON (e.g. a
        // proxy 502 HTML page), and we must not let that mask the real status.
        let data = {};
        try {
            data = await response.json();
        } catch (parseError) {
            data = {};
        }

        // Force synchronous removal - find and remove immediately
        removeLoadingMessage(loadingId);

        if (!response.ok) {
            // The backend sends a user-facing `response` for handled cases (auth,
            // timeout, content filter) — show it verbatim. Otherwise fall back to
            // the `error` field, then a generic message, so failures are never
            // silently swallowed as a blank or "Connection error".
            if (data.response) {
                addMessage(data.response, 'assistant');
            } else {
                addMessage(`❌ ${data.error || `Server error (${response.status})`}`, 'assistant');
            }
            return;
        }

        // Add the response message with function calls if present
        const functionCalls = data.function_calls ? data.function_calls.map(fc => fc.function || fc.name) : [];
        addMessage(data.response || '(no response)', 'assistant', false, functionCalls);
    } catch (error) {
        // Force synchronous removal
        removeLoadingMessage(loadingId);
        
        addMessage('❌ Connection error', 'assistant');
    } finally {
        sendButton.disabled = false;
        sendButton.textContent = 'Send';
        userInput.disabled = false;
        userInput.focus();
    }
});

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
        assistantLabel.textContent = 'Assistant:';
        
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
        mcpBadge.textContent = `MCP Tools used: ${functionCalls.join(', ')}`;
        messageDiv.appendChild(mcpBadge);
    }
    
    chatContainer.appendChild(messageDiv);
    
    // Scroll to the new message
    setTimeout(() => {
        messageDiv.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }, 100);
    
    return messageId;
}
