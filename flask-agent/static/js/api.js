// HTTP client for the Flask backend (contract v1) + the SSE frame parser.
// Every call is same-origin with credentials so the durable client cookie is
// sent; JSON bodies are parsed leniently (an empty/invalid body becomes {}).

const BASE = '';

async function request(path, { method = 'GET', body, signal } = {}) {
    const init = { method, credentials: 'include', signal, headers: {} };
    if (body !== undefined) {
        init.headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(body);
    }
    const resp = await fetch(BASE + path, init);
    let data = {};
    try { data = await resp.json(); } catch (e) { data = {}; }
    return { ok: resp.ok, status: resp.status, data: data || {} };
}

export const api = {
    health: () => request('/health'),
    getModels: () => request('/models'),
    modelHealth: (ids) => request('/model_health', { method: 'POST', body: { ids } }),
    listConversations: () => request('/conversations'),
    createConversation: () => request('/conversations', { method: 'POST', body: {} }),
    getMessages: (id) => request(`/conversations/${encodeURIComponent(id)}/messages`),
    renameConversation: (id, title) => request(`/conversations/${encodeURIComponent(id)}`, { method: 'PATCH', body: { title } }),
    deleteConversation: (id) => request(`/conversations/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    compactConversation: (id, lang, model) => request(`/conversations/${encodeURIComponent(id)}/compact`, { method: 'POST', body: { lang, model } }),
    getTrace: (id) => request(`/conversations/${encodeURIComponent(id)}/trace`),
    getContext: (id) => request(`/mcp/context?conversation_id=${encodeURIComponent(id)}`),
    getAudit: (limit = 20) => request(`/audit?limit=${encodeURIComponent(limit)}`),
    confirmAction: ({ token, confirmed, lang, model }) => request('/chat/confirm', { method: 'POST', body: { token, confirmed, lang, model } }),
    chat: (body) => request('/chat', { method: 'POST', body }),
};

// Parse one raw SSE frame ("event: x\ndata: {...}\n...") into {event, data}.
// Multiple data: lines are joined with "\n" as the SSE spec prescribes; the JSON
// payload is parsed leniently. Comment lines (":…") are ignored.
export function parseSSEFrame(raw) {
    let event = 'message';
    const dataLines = [];
    for (const line of raw.split('\n')) {
        if (!line || line.startsWith(':')) continue;
        const idx = line.indexOf(':');
        const field = idx === -1 ? line : line.slice(0, idx);
        let value = idx === -1 ? '' : line.slice(idx + 1);
        if (value.startsWith(' ')) value = value.slice(1);
        if (field === 'event') event = value.trim();
        else if (field === 'data') dataLines.push(value);
    }
    if (!dataLines.length && event === 'message') return null;
    const dataStr = dataLines.join('\n');
    let data = {};
    if (dataStr) {
        try { data = JSON.parse(dataStr); } catch (e) { data = { raw: dataStr }; }
    }
    return { event, data };
}

// POST /chat/stream and dispatch every SSE frame to onEvent(kind, payload).
// Resolves {streamed:true} when the stream ends, or {streamed:false, ok, status,
// data} when the server answered with plain JSON (validation error, etc.).
// Abort through `signal`: fetch/reader throw an AbortError the caller handles.
export async function streamChat(body, { signal, onEvent } = {}) {
    const resp = await fetch(`${BASE}/chat/stream`, {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
        signal,
    });
    const ctype = resp.headers.get('Content-Type') || '';
    if (!ctype.includes('text/event-stream')) {
        let data = {};
        try { data = await resp.json(); } catch (e) { data = {}; }
        return { streamed: false, ok: resp.ok, status: resp.status, data: data || {} };
    }
    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true }).replace(/\r\n/g, '\n');
        let sep;
        while ((sep = buffer.indexOf('\n\n')) !== -1) {
            const raw = buffer.slice(0, sep);
            buffer = buffer.slice(sep + 2);
            const frame = parseSSEFrame(raw);
            if (frame && onEvent) onEvent(frame.event, frame.data);
        }
    }
    const tail = parseSSEFrame(buffer.trim());
    if (tail && onEvent) onEvent(tail.event, tail.data);
    return { streamed: true, ok: true, status: resp.status };
}
