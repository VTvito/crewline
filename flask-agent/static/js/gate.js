// The human-in-the-loop gate, drawn where the user is reading: a card in the
// chat that shows a proposed write, holds it until someone decides, and then
// stays there as the receipt.
//
// The path on top has four stations (proposed, waiting, confirmed, recorded)
// and a signal arm on the second one: level while the line is held, raised once
// the user confirms. The card sends nothing itself: `onDecide(confirmed)` does,
// and the server runs the arguments it stored, never anything coming from here.

import { t } from './state.js';
import { el, icon } from './ui.js';

// The id a successful write returns, by tool.
const RECORD_KEYS = {
    create_staffing_request: 'staffing_request_id',
    create_engagement: 'engagement_id',
    submit_staffing_proposal: 'proposal_id',
    enroll_consultants_in_course: 'enrollment_id',
    update_consultant_availability: 'consultant_id',
};

export const isWriteTool = (name) => Object.hasOwn(RECORD_KEYS, String(name));

// Id of the record a write produced, from the tool result ({message, record}).
export function recordIdOf(tool, result) {
    const record = (result && (result.record || result)) || {};
    return record[RECORD_KEYS[tool]];
}

// Translate `prefix + name`; fall back to the bare name made readable, so a new
// tool or parameter shows up before anyone adds a label for it.
export function labelFor(prefix, name) {
    const key = prefix + name;
    const text = t(key);
    return text === key ? String(name).replace(/_/g, ' ') : text;
}

function valueText(v) {
    if (v === null || v === undefined || v === '') return '—';
    if (typeof v === 'boolean') return t(v ? 'valueYes' : 'valueNo');
    if (Array.isArray(v) && v.every((x) => x === null || typeof x !== 'object')) return v.join(', ') || '—';
    if (typeof v === 'object') { try { return JSON.stringify(v); } catch (e) { return String(v); } }
    return String(v);
}

function fieldsList(args) {
    const entries = args && typeof args === 'object' ? Object.entries(args) : [];
    if (!entries.length) return null;
    return el('dl', { class: 'gate-fields' }, entries.map(([k, v]) => el('div', { class: 'gate-field' }, [
        el('dt', { text: labelFor('arg_', k), title: k }),
        el('dd', { text: valueText(v) }),
    ])));
}

// The exact call the server is holding, for whoever wants to look inside.
function callDetails(pa) {
    return el('details', { class: 'gate-call' }, [
        el('summary', { text: t('gateShowCall') }),
        el('p', { class: 'gate-call-note', text: t('gateCallNote') }),
        el('pre', { text: `${pa.tool || '?'}(${JSON.stringify(pa.arguments || {}, null, 2)})` }),
    ]);
}

function signalArm() {
    return el('span', { class: 'signal', 'aria-hidden': 'true' }, [el('span', { class: 'signal-arm' })]);
}

function sentence(text) {
    const s = String(text || '');
    return s.charAt(0).toUpperCase() + s.slice(1);
}

// Outcome of a decided action, from the body of POST /chat/confirm (200).
// A confirmed write can still fail: the server reports it in function_calls.
export function outcomeOf(confirmed, pa, data = {}) {
    if (!confirmed) return { state: 'cancelled', auditId: data.audit_id };
    const call = (data.function_calls || []).find((c) => c && c.function === pa.tool) || {};
    if (call.error) return { state: 'failed', error: String(call.error), auditId: data.audit_id };
    return { state: 'recorded', recordId: recordIdOf(pa.tool, call.result), auditId: data.audit_id };
}

// Build a card. `outcome` (from the stored trace) draws an already decided one.
// onDecide(confirmed) resolves to {outcome} or, when nothing was decided,
// {error, final}: `final` means asking again is pointless (expired, already used).
export function createGate(pa, { onDecide = null, outcome = null } = {}) {
    const titleId = `gate-${pa.token || Math.random().toString(36).slice(2)}`;
    const title = el('p', { class: 'gate-title', id: titleId });
    const stations = ['stepProposed', 'stepWaiting', 'stepConfirmed', 'stepRecorded'].map((key) =>
        el('li', { class: 'station' }, [el('span', { class: 'station-dot', 'aria-hidden': 'true' }), el('span', { class: 'station-name', text: t(key) })]));
    stations[1].prepend(signalArm());
    const expiry = el('span', { class: 'gate-expiry' });
    const status = el('p', { class: 'gate-status', 'aria-live': 'polite' });
    const yes = el('button', { type: 'button', class: 'btn btn-primary gate-confirm' }, [icon('check'), t('confirmYes')]);
    const no = el('button', { type: 'button', class: 'btn gate-cancel' }, [icon('close'), t('confirmNo')]);
    const actions = el('div', { class: 'gate-actions' }, [yes, no, expiry]);
    const card = el('div', {
        class: 'gate', role: 'group', tabindex: '-1', 'aria-labelledby': titleId, 'data-token': pa.token || '',
    }, [
        el('ol', { class: 'path', 'aria-label': t('gatePathAria') }, stations),
        title,
        pa.summary && el('p', { class: 'gate-summary', text: sentence(pa.summary) }),
        fieldsList(pa.arguments),
        callDetails(pa),
        actions,
        status,
    ]);
    let timer = null;

    // reached: how many stations are behind us. The next one is where we stand.
    function draw(state, reached) {
        card.dataset.state = state;
        stations.forEach((s, i) => {
            s.classList.toggle('is-done', i < reached);
            s.classList.toggle('is-here', i === reached);
            if (i === reached) s.setAttribute('aria-current', 'step'); else s.removeAttribute('aria-current');
        });
    }

    function close() {
        clearInterval(timer);
        actions.remove();
    }

    function settle(result) {
        close();
        const { state, recordId, auditId, error } = result;
        const audit = auditId ? ` ${t('gateAudit', { id: auditId })}` : '';
        if (state === 'recorded') {
            draw('recorded', 4);
            title.replaceChildren(t('gateRecorded'));
            if (recordId) title.append(' ', el('strong', { class: 'gate-record', text: recordId }));
            status.textContent = t('gateRecordedNote') + audit;
        } else if (state === 'failed') {
            draw('failed', 3);
            stations[3].querySelector('.station-name').textContent = t('stepFailed');
            title.textContent = t('gateFailed');
            status.textContent = (error || t('tlError')) + audit;
        } else if (state === 'cancelled') {
            draw('cancelled', 2);
            stations[2].querySelector('.station-name').textContent = t('stepCancelled');
            title.textContent = t('gateCancelled');
            status.textContent = t('gateCancelledNote') + audit;
        } else {
            draw('closed', 1);
            title.textContent = t('gateClosed');
            status.textContent = error || t('confirmExpired');
        }
    }

    function tick() {
        const left = Date.parse(pa.expires_at || '') - Date.now();
        if (isNaN(left)) return;
        if (left <= 0) { settle({ state: 'closed' }); return; }
        expiry.textContent = t('gateExpiresIn', { minutes: Math.ceil(left / 60000) });
    }

    async function decide(confirmed) {
        clearInterval(timer);
        yes.disabled = true; no.disabled = true;
        status.textContent = t(confirmed ? 'gateRunning' : 'confirmSending');
        if (confirmed) draw('running', 2);
        let res;
        try { res = await onDecide(confirmed); } catch (e) { res = { error: t('connError') }; }
        if (res.outcome) { settle(res.outcome); return; }
        if (res.final) { settle({ state: 'closed', error: res.error }); return; }
        draw('waiting', 1);
        yes.disabled = false; no.disabled = false;
        status.textContent = res.error || t('connError');
        wait();
    }

    function wait() {
        tick();
        if (card.dataset.state === 'waiting') timer = setInterval(tick, 15000);
    }

    if (outcome) {
        settle(outcome);
    } else {
        draw('waiting', 1);
        title.textContent = t('gateWaiting');
        yes.addEventListener('click', () => decide(true));
        no.addEventListener('click', () => decide(false));
        wait();
    }
    return card;
}
