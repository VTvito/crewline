// Crewline mock backend for UI checks (no dependencies, Node http only).
//
//   node mock-server.mjs [--port 5055] [--lang it]   # standalone (seed language, default en)
//   import { startMockServer } from './mock-server.mjs'   # from eval.mjs
//
// Serves flask-agent/static/ and fakes every endpoint of the Crewline
// integration contract v1 with realistic sample data (consultants on
// @example.com, CON-*, ENG-2026-*, SR-2026-*):
//   POST /chat/stream   SSE: meta, tools, tool_call, status, tool_result, delta
//                       (Markdown incl. a table), usage, done. A message that
//                       mentions "staffing request"/"richiesta di staffing"
//                       ends with a confirmation.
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
    '.md': 'text/markdown; charset=utf-8', '.txt': 'text/plain; charset=utf-8', '.ico': 'image/x-icon', '.woff2': 'font/woff2',
};

// ── Sample data ──────────────────────────────────────────────────────────────
const MODELS = [
    { id: 'openai/gpt-4o-mini', name: 'OpenAI: GPT-4o mini', prompt_price: '0.00000015', completion_price: '0.0000006', context_length: 128000 },
    { id: 'anthropic/claude-sonnet-4', name: 'Anthropic: Claude Sonnet 4', prompt_price: '0.000003', completion_price: '0.000015', context_length: 200000 },
    { id: 'meta-llama/llama-3.3-70b-instruct:free', name: 'Meta: Llama 3.3 70B (free)', prompt_price: '0', completion_price: '0', context_length: 131072 },
];

const ENGAGEMENTS = [
    { engagement_id: 'ENG-2026-001', engagement_name: 'Cloud Migration Program', client_name: 'Bramblewick Bank', practice_area: 'Cloud & Infrastructure', expected_start: '2026-11-16', priority: 'high', status: 'planned', staffing_coverage: { covered: false, gap_count: 2 } },
    { engagement_id: 'ENG-2026-003', engagement_name: 'Customer Analytics Dashboards', client_name: 'Quillhaven Retail Group', practice_area: 'Data & AI', expected_start: '2026-12-14', priority: 'medium', status: 'planned', staffing_coverage: { covered: false, gap_count: 1 } },
    { engagement_id: 'ENG-2026-004', engagement_name: 'Demand Forecasting ML Platform', client_name: 'Hollowbrook Foods', practice_area: 'Data & AI', expected_start: '2027-01-18', priority: 'high', status: 'planned', staffing_coverage: { covered: false, gap_count: 2 } },
];

const CONSULTANTS = [
    { consultant_id: 'CON-10001', first_name: 'Amara', last_name: 'Okafor', role: 'Cloud Architect', email: 'amara.okafor@example.com', skills: 'Azure, Cloud Architecture, Kubernetes', availableIt: '1 ott', availableEn: 'Oct 1' },
    { consultant_id: 'CON-10002', first_name: 'Lukas', last_name: 'Brandt', role: 'Platform Engineer', email: 'lukas.brandt@example.com', skills: 'Kubernetes, Docker, Terraform', availableIt: '1 dic', availableEn: 'Dec 1' },
    { consultant_id: 'CON-10003', first_name: 'Sofia', last_name: 'Lindqvist', role: 'DevOps Engineer', email: 'sofia.lindqvist@example.com', skills: 'Docker, CI/CD, Kubernetes', availableIt: '3 ott', availableEn: 'Oct 3' },
];
const fullName = (c) => `${c.first_name} ${c.last_name}`;

function answerFor(lang) {
    const it = lang === 'it';
    const rows = CONSULTANTS.map((c) => `| ${fullName(c)} | ${c.role} | ${c.skills} | ${it ? c.availableIt : c.availableEn} |`).join('\n');
    return it
        ? `Ho trovato **3 consulenti** con competenze **Azure** o **Kubernetes**:\n\n` +
          `| Nome | Ruolo | Competenze | Disponibile dal |\n|---|---|---|---|\n${rows}\n\n` +
          `**Consiglio:** Lukas Brandt è il più forte su Kubernetes ma è impegnato fino a dicembre; ` +
          `per una partenza immediata proporrei *Sofia Lindqvist*.\n\n- Vuoi che analizzi il gap per l'ingaggio \`ENG-2026-001\`?`
        : `I found **3 consultants** with **Azure** or **Kubernetes** skills:\n\n` +
          `| Name | Role | Skills | Available from |\n|---|---|---|---|\n${rows}\n\n` +
          `**Suggestion:** Lukas Brandt is the strongest on Kubernetes but is staffed until December; ` +
          `for an immediate start I would propose *Sofia Lindqvist*.\n\n- Shall I analyze the gap for engagement \`ENG-2026-001\`?`;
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
        titles: ['Staffing the Security Posture Assessment', 'Kubernetes courses for the platform team'],
        reply: 'Here is a summary of the request.',
    },
    it: {
        titles: ['Staffing del Security Posture Assessment', 'Corsi Kubernetes per il team di piattaforma'],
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

    const wantsWrite = /staffing request|richiesta di staffing/i.test(message);
    if (wantsWrite) {
        const listId = 'call_' + randomUUID().slice(0, 8);
        add('tools', { tools: ['list_understaffed_engagements'] }, 120);
        add('tool_call', { id: listId, name: 'list_understaffed_engagements', args: {} });
        add('status', { tool: 'list_understaffed_engagements' });
        add('tool_result', { id: listId, name: 'list_understaffed_engagements', ok: true, duration_ms: 212, summary: lang === 'en' ? '3 understaffed engagements (ENG-2026-001, ENG-2026-003, ENG-2026-004)' : '3 ingaggi con ruoli scoperti (ENG-2026-001, ENG-2026-003, ENG-2026-004)', count: 3 }, 400);
        const token = randomUUID();
        const args = {
            role: 'Kubernetes Engineer', required_skills: ['Kubernetes', 'Terraform'], office: 'London',
            urgency: 'high', contract_type: 'internal', daily_rate_min: 750, daily_rate_max: 950,
            engagement_reference: 'ENG-2026-001',
        };
        const summary = lang === 'en'
            ? "open a staffing request for role 'Kubernetes Engineer'"
            : "aprire una richiesta di staffing per il profilo 'Kubernetes Engineer'";
        const expires = new Date(Date.now() + 10 * 60000).toISOString();
        const pa = { token, tool: 'create_staffing_request', arguments: args, summary, expires_at: expires };
        pending.set(token, { conversationId: conv.id, turnId, tool: pa.tool, arguments: args, summary, used: false, lang, model });
        const response = lang === 'en'
            ? `⚠️ I'm about to **${summary}**. Do you confirm this action?`
            : `⚠️ Sto per **${summary}**. Confermi l'operazione?`;
        traceEvent(conv, turnId, 'tool_call', { id: listId, name: 'list_understaffed_engagements', args: {} });
        traceEvent(conv, turnId, 'tool_result', { id: listId, name: 'list_understaffed_engagements', ok: true, duration_ms: 212, summary: lang === 'en' ? '3 engagements' : '3 ingaggi', count: 3 }, 212);
        traceEvent(conv, turnId, 'confirmation', pa);
        conv.context = { projects: {}, last_queried_engagements: ENGAGEMENTS, last_search_results: [] };
        pushMessage(conv, 'assistant', response, { turn_id: turnId, model });
        add('confirmation', {
            response, requires_confirmation: true, pending_action: pa, conversation_id: conv.id, model,
            function_calls: [{ function: 'list_understaffed_engagements', arguments: {} }], mcp_enabled: true, turn_id: turnId,
        }, 200);
        return { steps, conv };
    }

    const callId = 'call_' + randomUUID().slice(0, 8);
    const args = { skills: ['Azure', 'Kubernetes'] };
    add('tools', { tools: ['search_consultants'] }, 150);
    add('tool_call', { id: callId, name: 'search_consultants', args });
    add('status', { tool: 'search_consultants' });
    add('tool_result', { id: callId, name: 'search_consultants', ok: true, duration_ms: 348, summary: (lang === 'en' ? '3 consultants found' : '3 consulenti trovati') + ': ' + CONSULTANTS.map(fullName).join(', '), count: 3 }, 700);
    const answer = answerFor(lang);
    // Stream the answer in small chunks so the Stop button is observable.
    const chunks = answer.match(/[\s\S]{1,24}/g) || [];
    chunks.forEach((c, i) => add('delta', { text: c }, i === 0 ? 250 : 45));
    const usage = { prompt_tokens: 3184, completion_tokens: 212, total_tokens: 3396, cost_usd: 0.000605, duration_ms: 2140, model, llm_calls: 2 };
    add('usage', usage, 60);
    add('done', {
        response: answer, function_calls: [{ function: 'search_consultants', arguments: args }], mcp_enabled: true,
        session_id: conv.id, conversation_id: conv.id, model, provider: 'openrouter', turn_id: turnId, usage,
    });
    traceEvent(conv, turnId, 'tool_call', { id: callId, name: 'search_consultants', args });
    traceEvent(conv, turnId, 'tool_result', { id: callId, name: 'search_consultants', ok: true, duration_ms: 348, summary: lang === 'en' ? '3 consultants found' : '3 consulenti trovati', count: 3 }, 348);
    traceEvent(conv, turnId, 'usage', usage, usage.duration_ms);
    conv.context = {
        projects: { apollo: { name: lang === 'en' ? 'Project Apollo' : 'Progetto Apollo', roles: [{ title: 'Cloud Architect' }, { title: 'DevOps Engineer' }] } },
        last_queried_engagements: ENGAGEMENTS,
        last_search_results: CONSULTANTS.map((c) => ({ consultant_id: c.consultant_id, first_name: c.first_name, last_name: c.last_name, role: c.role })),
    };
    pushMessage(conv, 'assistant', '', { turn_id: turnId, tool_calls: [{ id: callId, type: 'function', function: { name: 'search_consultants', arguments: JSON.stringify(args) } }] });
    pushMessage(conv, 'tool', '{"count":3}', { turn_id: turnId, tool_call_id: callId, name: 'search_consultants' });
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
            ? 'Done: staffing request **SR-2026-016** "Kubernetes Engineer" (London) is now open and linked to engagement `ENG-2026-001`.'
            : 'Fatto: la richiesta di staffing **SR-2026-016** "Kubernetes Engineer" (Londra) è aperta e collegata all\'ingaggio `ENG-2026-001`.')
        : (lang === 'en' ? 'Action cancelled: no staffing request was opened.' : 'Azione annullata: nessuna richiesta di staffing è stata aperta.');
    // Same shape as the tool server: {message, record}.
    const result = confirmed ? { message: "Staffing request 'Kubernetes Engineer' created", record: { staffing_request_id: 'SR-2026-016', ...p.arguments } } : { status: 'cancelled' };
    const usage = confirmed
        ? { prompt_tokens: 2210, completion_tokens: 48, total_tokens: 2258, cost_usd: 0.000360, duration_ms: 910, model: p.model, llm_calls: 1 }
        : null;
    if (conv) {
        traceEvent(conv, p.turnId, 'confirm_result', {
            token: body.token, tool: p.tool, decision: confirmed ? 'confirmed' : 'cancelled', ok: confirmed,
            duration_ms: confirmed ? 184 : null, audit_id: auditId, summary: confirmed ? (lang === 'en' ? 'SR-2026-016 created' : 'SR-2026-016 creata') : '',
        }, confirmed ? 184 : null);
        pushMessage(conv, 'tool', JSON.stringify(result), { turn_id: p.turnId, tool_call_id: 'call_write', name: p.tool });
        pushMessage(conv, 'assistant', response, { turn_id: p.turnId, model: p.model });
    }
    const fc = confirmed ? [{ function: p.tool, arguments: p.arguments, result }] : [];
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
        return sendJSON(res, 200, { session_id: c.id, ...(c.context || { projects: {}, last_queried_engagements: [], last_search_results: [] }) });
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
