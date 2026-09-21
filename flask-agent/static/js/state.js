// Tiny shared state + event bus so the modules stay decoupled.
// Modules read/write `state` and notify each other through `emit`/`on`.

export const state = {
    conversationId: null,   // active conversation (doubles as the MCP session id)
    model: '',              // model id sent with /chat
    provider: '',           // 'openai' | 'openrouter' (from /models)
    busy: false,            // a turn is streaming
    lastUserMessage: '',    // for "Regenerate"
    turnCounter: 0,         // local numbering of turns in the Agent timeline
};

const bus = new EventTarget();

export function emit(name, detail) {
    bus.dispatchEvent(new CustomEvent(name, { detail }));
}

export function on(name, fn) {
    bus.addEventListener(name, (e) => fn(e.detail));
}

// Convenience: the globals defined by i18n.js (classic script), wrapped so a
// module never has to reference them implicitly.
export const i18n = window.CrewlineI18N;
export const t = (key, vars) => i18n.t(key, vars);
