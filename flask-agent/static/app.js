// Use relative URL to ensure same-origin requests (required for cookies)
const API_BASE_URL = '';  // Empty string means same origin as the page
const chatContainer = document.getElementById('chat-container');
const chatForm = document.getElementById('chat-form');
const userInput = document.getElementById('user-input');
const sendButton = document.getElementById('send-button');
const clearButton = document.getElementById('clear-button');
const examplesContainer = document.getElementById('examples');

document.addEventListener('DOMContentLoaded', () => {
    const examples = document.querySelectorAll('.example-btn');
    examples.forEach(btn => {
        btn.addEventListener('click', () => {
            userInput.value = btn.dataset.message;
            userInput.focus();
        });
    });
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
        const response = await fetch(`${API_BASE_URL}/chat`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',  // CRITICAL: Send cookies for session persistence
            body: JSON.stringify({ message })
        });
        const data = await response.json();
        
        // Force synchronous removal - find and remove immediately
        removeLoadingMessage(loadingId);
        
        // Add the response message with function calls if present
        const functionCalls = data.function_calls ? data.function_calls.map(fc => fc.function || fc.name) : [];
        addMessage(data.response, 'assistant', false, functionCalls);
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
