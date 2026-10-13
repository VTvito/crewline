// Crewline mock backend for UI checks (no dependencies, Node http only).
//
//   node mock-server.mjs [--port 5055] [--lang it]   # standalone (seed language, default en)
//   import { startMockServer } from './mock-server.mjs'   # from eval.mjs
//
// Serves flask-agent/static/ and fakes every endpoint of the Crewline
// integration contract v1 with realistic sample data (Italian names on
// @example.com, TENDER-2026-*, JP-2026-*):
//   POST /chat/stream   SSE: meta, tools, tool_call, status, tool_result, delta
//                       (Markdown incl. a table), usage, done. A message that
//                       mentions "posizione"/"position" ends with a confirmation.
//   POST /chat          the same turn, non-streaming (done / confirmation JSON)
//   POST /chat/confirm  {token, confirmed, lang, model} -> done-shaped + audit_id
//                       (404 unknown token, 409 already decided)
//   GET  /conversations, POST /conversations, GET /conversations/<id>/messages,
//   PATCH/DELETE /conversations/<id>, POST /conversations/<id>/compact,
//   GET  /conversations/<id>/trace, GET /audit, GET /mcp/context, GET /mcp/status,
//   GET  /models (3, one free), POST /model_health, GET /health.

import http from 'node:http';
import { readFile } from 'node:fs/promises';
import { randomUUID } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { dirname, resolve, extname, sep } from 'node:path';

const __dirname = dirname(fileURLToPath(import.meta.url));
const STATIC_ROOT = resolve(__dirname, '..', '..', 'flask-agent', 'static');

const MIME = {
    '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8',
    '.mjs': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8',
    '.svg': 'image/svg+xml', '.png': 'image/png', '.json': 'application/json',
    '.md': 'text/markdown; charset=utf-8', '.txt': 'text/plain; charset=utf-8', '.ico': 'image/x-icon',
};

// ── Sample data ──────────────────────────────────────────────────────────────
const MODELS = [
    { id: 'openai/gpt-4o-mini', name: 'OpenAI: GPT-4o mini', prompt_price: '0.00000015', completion_price: '0.0000006', context_length: 128000 },
    { id: 'anthropic/claude-sonnet-4', name: 'Anthropic: Claude Sonnet 4', prompt_price: '0.000003', completion_price: '0.000015', context_length: 200000 },
    { id: 'meta-llama/llama-3.3-70b-instruct:free', name: 'Meta: Llama 3.3 70B (free)', prompt_price: '0', completion_price: '0', context_length: 131072 },
];

const TENDERS = [
    { tender_id: 'TENDER-2026-001', tender_name: 'Digital Transformation 2026', data_prevista: '2026-11-16', priorita: 'alta', stato: 'pianificata', gap: 2 },
    { tender_id: 'TENDER-2026-003', tender_name: 'Data Analytics 2026', data_prevista: '2026-12-14', priorita: 'media', stato: 'pianificata', gap: 1 },
    { tender_id: 'TENDER-2026-004', tender_name: 'Machine Learning Platform 2027', data_prevista: '2027-01-18', priorita: 'alta', stato: 'pianificata', gap: 3 },
];

const EMPLOYEES = [
    { id_dipendente: 'EMP-23456', nome: 'Giulia Bianchi', ruolo: 'Cloud Architect', email: 'giulia.bianchi@example.com', skills: 'Azure, Kubernetes, Terraform', disponibile: '1 dic', availableEn: 'Dec 1' },
    { id_dipendente: 'EMP-34567', nome: 'Francesco Esposito', ruolo: 'DevOps Engineer', email: 'francesco.esposito@example.com', skills: 'Docker, Kubernetes, Python', disponibile: '3 ott', availableEn: 'Oct 3' },
    { id_dipendente: 'EMP-12345', nome: 'Mario Rossi', ruolo: 'Senior Developer', email: 'mario.rossi@example.com', skills: 'Java, Azure, Spring Boot', disponibile: '1 ott', availableEn: 'Oct 1' },
];

function answerFor(lang) {
    const it = lang === 'it';
    const rows = EMPLOYEES.map((e) => `| ${e.nome} | ${e.ruolo} | ${e.skills} | ${it ? e.disponibile : e.availableEn} |`).join('\n');
    return it
        ? `Ho trovato **3 dipendenti** con competenze **Azure** e **Kubernetes**:\n\n` +
          `| Nome | Ruolo | Competenze | Disponibile dal |\n|---|---|---|---|\n${rows}\n\n` +
          `**Consiglio:** Giulia Bianchi è la più forte su Kubernetes ma è impegnata fino a dicembre; ` +
          `per una partenza immediata proporrei *Francesco Esposito*.\n\n- Vuoi che analizzi il gap per la gara \`TENDER-2026-001\`?`
        : `I found **3 employees** with **Azure** and **Kubernetes** skills:\n\n` +
          `| Name | Role | Skills | Available from |\n|---|---|---|---|\n${rows}\n\n` +
          `**Suggestion:** Giulia Bianchi is the strongest on Kubernetes but is busy until December; ` +
          `for an immediate start I would propose *Francesco Esposito*.\n\n- Shall I analyze the gap for tender \`TENDER-2026-001\`?`;
}

// ── In-memory state ──────────────────────────────────────────────────────────
const conversations = new Map();   // id -> {id, title, created_at, updated_at, messages[], trace[], context}
const pending = new Map();         // token -> {conversationId, turnId, tool, arguments, summary, used}
const audit = [];

const now = () => new Date().toISOString();

// Language of the seeded sidebar conversations; set by startMockServer({lang}).
let seedLang = 'en';

const SEED = {
    en: {
        titles: ['Staffing the Cybersecurity 2026 tender', 'Kubernetes courses for the DevOps team'],
        reply: 'Here is a summary of the request.',
    },
    it: {
        titles: ['Staffing gara Cybersecurity 2026', 'Corsi Kubernetes per il team DevOps'],
        reply: 'Ecco un riepilogo della richiesta.',
    },
};

function seedConversations() {
    conversations.clear();
    const yesterday = new Date(Date.now() - 86400000).toISOString();
    const week = new Date(Date.now() - 4 * 86400000).toISOString();
    const { titles, reply } = SEED[seedLang];
    [
        { title: titles[0], ts: yesterday },
        { title: titles[1], ts: week },
    ].forEach(({ title, ts }) => {
        const id = randomUUID();
        conversations.set(id, {
            id, title, created_at: ts, updated_at: ts, trace: [], context: null,
            messages: [
                { id: 1, role: 'user', content: title, created_at: ts, turn_id: 't0' },
                { id: 2, role: 'assistant', content: reply, created_at: ts, turn_id: 't0' },
            ],
        });
    });
}

function getOrCreateConversation(id, firstMessage) {
    let c = id && conversations.get(id);
    if (!c) {
        const cid = randomUUID();
        c = { id: cid, title: null, created_at: now(), updated_at: now(), messages: [], trace: [], context: null };
        conversations.set(cid, c);
    }
    if (!c.title && firstMessage) c.title = firstMessage.slice(0, 60);
    c.updated_at = now();
    return c;
}

function pushMessage(c, role, content, extra = {}) {
    c.messages.push({ id: c.messages.length + 1, role, content, created_at: now(), ...extra });
}

function traceEvent(c, turnId, kind, payload, durationMs = null) {
    const seq = c.trace.filter((e) => e.turn_id === turnId).length + 1;
    c.trace.push({ turn_id: turnId, seq, kind, payload, duration_ms: durationMs, created_at: now() });
}

// ── Helpers ──────────────────────────────────────────────────────────────────
function sendJSON(res, status, body) {
    const data = JSON.stringify(body);
    res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', 'Cache-Control': 'no-store' });
    res.end(data);
}

async function readBody(req) {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    if (!chunks.length) return {};
    try { return JSON.parse(Buffer.concat(chunks).toString('utf8')) || {}; } catch { return {}; }
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function serveStatic(res, pathname) {
    const rel = decodeURIComponent(pathname === '/' ? '/index.html' : pathname);
    const file = resolve(STATIC_ROOT, '.' + rel);
    if (file !== STATIC_ROOT && !file.startsWith(STATIC_ROOT + sep)) { sendJSON(res, 404, { error: 'not found' }); return; }
    try {
        const data = await readFile(file);
        res.writeHead(200, { 'Content-Type': MIME[extname(file).toLowerCase()] || 'application/octet-stream', 'Cache-Control': 'no-store' });
        res.end(data);
    } catch {
        sendJSON(res, 404, { error: 'not found' });
    }
}

// ── The scripted turn (shared by /chat/stream and /chat) ─────────────────────
// Produces [kind, payload, delayMs] steps; the stream writes them with delays.
function buildTurn(body) {
    const message = String(body.message || '');
    const lang = body.lang === 'it' ? 'it' : 'en';
    const model = MODELS.some((m) => m.id === body.model) ? body.model : MODELS[0].id;
    const conv = getOrCreateConversation(body.conversation_id, message);
    const turnId = randomUUID();
    const requestId = randomUUID().slice(0, 8);
    pushMessage(conv, 'user', message, { turn_id: turnId });

    const steps = [];
    const add = (kind, payload, delay = 0) => steps.push([kind, payload, delay]);
    add('meta', { request_id: requestId, turn_id: turnId, conversation_id: conv.id, model, provider: 'openrouter' });

    const wantsWrite = /posizione|position/i.test(message);
    if (wantsWrite) {
        const listId = 'call_' + randomUUID().slice(0, 8);
        add('tools', { tools: ['list_incomplete_tenders'] }, 120);
        add('tool_call', { id: listId, name: 'list_incomplete_tenders', args: {} });
        add('status', { tool: 'list_incomplete_tenders' });
        add('tool_result', { id: listId, name: 'list_incomplete_tenders', ok: true, duration_ms: 212, summary: lang === 'en' ? '3 tenders with uncovered roles (TENDER-2026-001, TENDER-2026-003, TENDER-2026-004)' : '3 gare con posizioni scoperte (TENDER-2026-001, TENDER-2026-003, TENDER-2026-004)', count: 3 }, 400);
        const token = randomUUID();
        const args = {
            ruolo: 'Senior Go Developer', required_skills: ['Go', 'Kubernetes', 'AWS'], sede: 'Roma',
            urgenza: 'alta', contratto: 'tempo_indeterminato', ral_min: 45000, ral_max: 60000,
            tender_reference: 'TENDER-2026-001',
        };
        const summary = lang === 'en'
            ? 'Open a "Senior Go Developer" position in Roma for tender TENDER-2026-001 (urgency high)'
            : 'Aprire la posizione "Senior Go Developer" a Roma per la gara TENDER-2026-001 (urgenza alta)';
        const expires = new Date(Date.now() + 10 * 60000).toISOString();
        const pa = { token, tool: 'create_job_position', arguments: args, summary, expires_at: expires };
        pending.set(token, { conversationId: conv.id, turnId, tool: pa.tool, arguments: args, summary, used: false, lang, model });
        const response = lang === 'en'
            ? `I prepared the action below. **Review it in the Agent panel** and confirm to open the position.\n\n> ${summary}`
            : `Ho preparato l'azione qui sotto. **Rivedila nel pannello Agente** e conferma per aprire la posizione.\n\n> ${summary}`;
        traceEvent(conv, turnId, 'tool_call', { id: listId, name: 'list_incomplete_tenders', args: {} });
        traceEvent(conv, turnId, 'tool_result', { id: listId, name: 'list_incomplete_tenders', ok: true, duration_ms: 212, summary: lang === 'en' ? '3 tenders' : '3 gare', count: 3 }, 212);
        traceEvent(conv, turnId, 'confirmation', pa);
        conv.context = { projects: {}, last_queried_tenders: TENDERS, last_search_results: [] };
        pushMessage(conv, 'assistant', response, { turn_id: turnId, model });
        add('confirmation', {
            response, requires_confirmation: true, pending_action: pa, conversation_id: conv.id, model,
            function_calls: [{ function: 'list_incomplete_tenders', arguments: {} }], mcp_enabled: true, turn_id: turnId,
        }, 200);
        return { steps, conv };
    }

    const callId = 'call_' + randomUUID().slice(0, 8);
    const args = { skills: ['Azure', 'Kubernetes'], match_all: false };
    add('tools', { tools: ['search_employees'] }, 150);
    add('tool_call', { id: callId, name: 'search_employees', args });
    add('status', { tool: 'search_employees' });
    add('tool_result', { id: callId, name: 'search_employees', ok: true, duration_ms: 348, summary: (lang === 'en' ? '3 employees found' : '3 dipendenti trovati') + ': Giulia Bianchi, Francesco Esposito, Mario Rossi', count: 3 }, 700);
    const answer = answerFor(lang);
    // Stream the answer in small chunks so the Stop button is observable.
    const chunks = answer.match(/[\s\S]{1,24}/g) || [];
    chunks.forEach((c, i) => add('delta', { text: c }, i === 0 ? 250 : 45));
    const usage = { prompt_tokens: 3184, completion_tokens: 212, total_tokens: 3396, cost_usd: 0.000605, duration_ms: 2140, model, llm_calls: 2 };
    add('usage', usage, 60);
    add('done', {
        response: answer, function_calls: [{ function: 'search_employees', arguments: args }], mcp_enabled: true,
        session_id: conv.id, conversation_id: conv.id, model, provider: 'openrouter', turn_id: turnId, usage,
    });
    traceEvent(conv, turnId, 'tool_call', { id: callId, name: 'search_employees', args });
    traceEvent(conv, turnId, 'tool_result', { id: callId, name: 'search_employees', ok: true, duration_ms: 348, summary: lang === 'en' ? '3 employees found' : '3 dipendenti trovati', count: 3 }, 348);
    traceEvent(conv, turnId, 'usage', usage, usage.duration_ms);
    conv.context = {
        projects: { apollo: { name: lang === 'en' ? 'Project Apollo' : 'Progetto Apollo', roles: [{ title: 'Cloud Architect' }, { title: 'DevOps Engineer' }] } },
        last_queried_tenders: TENDERS,
        last_search_results: EMPLOYEES.map((e) => ({ id: e.id_dipendente, name: e.nome, role: e.ruolo })),
    };
    pushMessage(conv, 'assistant', '', { turn_id: turnId, tool_calls: [{ id: callId, type: 'function', function: { name: 'search_employees', arguments: JSON.stringify(args) } }] });
    pushMessage(conv, 'tool', '{"count":3}', { turn_id: turnId, tool_call_id: callId, name: 'search_employees' });
    pushMessage(conv, 'assistant', answer, { turn_id: turnId, model });
    return { steps, conv };
}

async function handleStream(req, res, body) {
    if (!String(body.message || '').trim()) { sendJSON(res, 400, { error: 'Message is required', code: 'validation_error' }); return; }
    const { steps } = buildTurn(body);
    res.writeHead(200, { 'Content-Type': 'text/event-stream; charset=utf-8', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
    let closed = false;
    res.on('close', () => { closed = true; });
    for (const [kind, payload, delay] of steps) {
        if (delay) await sleep(delay);
        if (closed) return;
        res.write(`event: ${kind}\ndata: ${JSON.stringify(payload)}\n\n`);
    }
    res.end();
}

function handleChat(res, body) {
    if (!String(body.message || '').trim()) { sendJSON(res, 400, { error: 'Message is required', code: 'validation_error' }); return; }
    const { steps } = buildTurn(body);
    const last = steps[steps.length - 1];
    sendJSON(res, 200, last[1]);
}

function handleConfirm(res, body) {
    const p = pending.get(String(body.token || ''));
    if (!p) { sendJSON(res, 404, { error: 'Unknown or expired request', code: 'not_found' }); return; }
    if (p.used) { sendJSON(res, 409, { error: 'Action already decided', code: 'already_used' }); return; }
    p.used = true;
    const conv = conversations.get(p.conversationId);
    const confirmed = body.confirmed === true;
    const lang = body.lang === 'en' ? 'en' : (body.lang === 'it' ? 'it' : p.lang);
    const auditId = audit.length + 1;
    audit.unshift({
        id: auditId, ts: now(), conversation_id: p.conversationId, tool: p.tool, arguments: p.arguments,
        summary: p.summary, decision: confirmed ? 'confirmed' : 'cancelled', result_status: confirmed ? 'ok' : 'cancelled',
    });
    const response = confirmed
        ? (lang === 'en'
            ? 'Done: position **JP-2026-016** "Senior Go Developer" (Roma) is now open and linked to tender `TENDER-2026-001`.'
            : 'Fatto: la posizione **JP-2026-016** "Senior Go Developer" (Roma) è aperta e collegata alla gara `TENDER-2026-001`.')
        : (lang === 'en' ? 'Action cancelled: no position was opened.' : 'Azione annullata: nessuna posizione è stata aperta.');
    const usage = confirmed
        ? { prompt_tokens: 2210, completion_tokens: 48, total_tokens: 2258, cost_usd: 0.000360, duration_ms: 910, model: p.model, llm_calls: 1 }
        : null;
    if (conv) {
        traceEvent(conv, p.turnId, 'confirm_result', {
            token: body.token, tool: p.tool, decision: confirmed ? 'confirmed' : 'cancelled', ok: confirmed,
            duration_ms: confirmed ? 184 : null, audit_id: auditId, summary: confirmed ? (lang === 'en' ? 'JP-2026-016 created' : 'JP-2026-016 creata') : '',
        }, confirmed ? 184 : null);
        pushMessage(conv, 'assistant', response, { turn_id: p.turnId, model: p.model });
    }
    const fc = confirmed ? [{ function: p.tool, arguments: p.arguments, result: { id_job_position: 'JP-2026-016' } }] : [];
    sendJSON(res, 200, {
        response, function_calls: fc, mcp_enabled: true, session_id: p.conversationId, conversation_id: p.conversationId,
        model: p.model, provider: 'openrouter', turn_id: p.turnId, usage, audit_id: auditId,
        ...(confirmed ? { confirmed: true } : { cancelled: true }),
    });
}

// ── Router ───────────────────────────────────────────────────────────────────
async function route(req, res) {
    const url = new URL(req.url, 'http://localhost');
    const p = url.pathname;
    const m = req.method;

    if (m === 'GET' && p === '/health') return sendJSON(res, 200, { status: 'healthy', service: 'crewline-agent (mock)', mcp_enabled: true });
    if (m === 'GET' && p === '/models') {
        return sendJSON(res, 200, { provider: 'openrouter', default: MODELS[0].id, live: true, count: MODELS.length, models: MODELS });
    }
    if (m === 'POST' && p === '/model_health') {
        const body = await readBody(req);
        const out = {};
        (body.ids || []).forEach((id) => { out[id] = { state: 'ok', uptime: 99.1, latency: 820 }; });
        return sendJSON(res, 200, out);
    }
    if (m === 'GET' && p === '/mcp/status') {
        return sendJSON(res, 200, { mcp_server: 'http://localhost:8083', healthy: true, tools_count: 15, tools: [], write_tools_disabled: false });
    }
    if (m === 'GET' && p === '/mcp/context') {
        const c = conversations.get(url.searchParams.get('conversation_id') || '');
        if (!c) return sendJSON(res, 200, { error: 'No such conversation', conversation_id: null });
        return sendJSON(res, 200, { session_id: c.id, ...(c.context || { projects: {}, last_queried_tenders: [], last_search_results: [] }) });
    }
    if (m === 'GET' && p === '/audit') {
        const limit = Math.max(1, Math.min(200, parseInt(url.searchParams.get('limit') || '50', 10) || 50));
        return sendJSON(res, 200, { entries: audit.slice(0, limit) });
    }
    if (m === 'POST' && p === '/chat/stream') return handleStream(req, res, await readBody(req));
    if (m === 'POST' && p === '/chat') return handleChat(res, await readBody(req));
    if (m === 'POST' && p === '/chat/confirm') return handleConfirm(res, await readBody(req));

    if (p === '/conversations') {
        if (m === 'GET') {
            const list = [...conversations.values()]
                .filter((c) => c.messages.length)
                .sort((a, b) => b.updated_at.localeCompare(a.updated_at))
                .map((c) => ({ id: c.id, title: c.title, created_at: c.created_at, updated_at: c.updated_at, message_count: c.messages.length }));
            return sendJSON(res, 200, { conversations: list });
        }
        if (m === 'POST') {
            const c = getOrCreateConversation(null, null);
            return sendJSON(res, 201, { id: c.id, title: null, message_count: 0 });
        }
    }
    const cm = p.match(/^\/conversations\/([^/]+)(\/(messages|trace|compact))?$/);
    if (cm) {
        const c = conversations.get(decodeURIComponent(cm[1]));
        if (!c) return sendJSON(res, 404, { error: 'Conversation not found', code: 'not_found' });
        const sub = cm[3];
        if (!sub && m === 'PATCH') {
            const body = await readBody(req);
            const title = String(body.title || '').trim();
            if (!title) return sendJSON(res, 400, { error: 'title required' });
            c.title = title.slice(0, 120);
            return sendJSON(res, 200, { success: true, id: c.id, title: c.title });
        }
        if (!sub && m === 'DELETE') { conversations.delete(c.id); return sendJSON(res, 200, { success: true, id: c.id }); }
        if (sub === 'messages' && m === 'GET') return sendJSON(res, 200, { id: c.id, title: c.title, model: MODELS[0].id, lang: seedLang, messages: c.messages });
        if (sub === 'trace' && m === 'GET') return sendJSON(res, 200, { events: c.trace });
        if (sub === 'compact' && m === 'POST') {
            const n = Math.max(0, c.messages.length - 4);
            return sendJSON(res, 200, { success: n > 0, compacted: n });
        }
        return sendJSON(res, 405, { error: 'method not allowed' });
    }

    if (m === 'GET') return serveStatic(res, p);
    return sendJSON(res, 404, { error: 'not found' });
}

export function startMockServer(port = 0, host = '127.0.0.1', { lang = 'en' } = {}) {
    seedLang = lang === 'it' ? 'it' : 'en';
    seedConversations();
    const server = http.createServer((req, res) => {
        route(req, res).catch((e) => {
            if (!res.headersSent) sendJSON(res, 500, { error: 'mock error', detail: String(e) });
            else res.end();
        });
    });
    return new Promise((resolveStart, reject) => {
        server.once('error', reject);
        server.listen(port, host, () => {
            const { port: actual } = server.address();
            resolveStart({ server, url: `http://${host}:${actual}` });
        });
    });
}

// Standalone mode.
if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
    const i = process.argv.indexOf('--port');
    const port = i > -1 ? parseInt(process.argv[i + 1], 10) || 5055 : 5055;
    const li = process.argv.indexOf('--lang');
    const { url } = await startMockServer(port, '127.0.0.1', { lang: li > -1 ? process.argv[li + 1] : 'en' });
    console.log(`Crewline mock backend listening on ${url}`);
}
