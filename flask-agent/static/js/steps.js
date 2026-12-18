// The stops of a turn: one row per tool call, shown in the chat above the answer.
// Open while the agent works, folded into "Used 2 tools, 560 ms" once the answer
// starts. The Agent panel keeps the full story: arguments, results, errors.

import { t } from './state.js';
import { el, formatDuration } from './ui.js';
import { labelFor } from './gate.js';

// createSteps({names}) draws the finished steps of a stored turn;
// createSteps({live: true}) starts empty, in the "Working…" state.
export function createSteps({ live = false, names = [] } = {}) {
    const summary = el('summary', { class: 'steps-summary' });
    const list = el('ol', { class: 'steps-list' });
    const node = el('details', { class: 'steps' }, [summary, list]);
    const rows = new Map();   // id -> {row, name, running, ms}
    let seq = 0;

    const all = () => [...rows.values()];

    function addRow(id, name, running) {
        const meta = el('span', { class: 'step-meta' });
        const row = el('li', { class: `step${running ? ' is-running' : ''}` }, [
            el('span', { class: 'step-label', text: labelFor('tool_', name) }),
            el('code', { class: 'step-name', text: name }),
            meta,
        ]);
        rows.set(id, { row, meta, name, running, ms: null });
        list.appendChild(row);
    }

    function setLive() {
        node.classList.add('is-live');
        node.hidden = false;
        node.open = rows.size > 0;
        summary.textContent = t('thinking');
    }

    // instant: fold without the animation, when what follows must not move.
    function settle({ instant = false } = {}) {
        node.classList.toggle('is-instant', instant);
        node.classList.remove('is-live');
        node.open = false;
        node.hidden = rows.size === 0;
        const count = rows.size;
        const ms = all().reduce((sum, r) => sum + (r.ms || 0), 0);
        const used = count === 1 ? t('stepsOne') : t('stepsMany', { count });
        summary.textContent = ms ? `${used}, ${formatDuration(ms)}` : used;
    }

    if (live) {
        setLive();
    } else {
        names.forEach((name) => addRow(`stored-${++seq}`, name, false));
        settle();
    }

    return {
        node,
        settle,
        start(id, name) {
            // The server also sends the legacy `status` event for the same call.
            if (!id && all().some((r) => r.running && r.name === name)) return;
            addRow(id || `local-${++seq}`, name, true);
            setLive();
        },
        finish(id, { name, ok, duration_ms: ms, count } = {}) {
            const r = rows.get(id) || all().find((x) => x.running && x.name === name);
            if (!r) return;
            r.running = false;
            r.ms = ms ?? null;
            r.row.classList.remove('is-running');
            r.row.classList.toggle('is-error', ok === false);
            const bits = [];
            if (ok === false) bits.push(t('tlError'));
            else if (count != null) bits.push(count === 1 ? t('tlCountOne') : t('tlCount', { count }));
            if (ms != null) bits.push(formatDuration(ms));
            r.meta.textContent = bits.join(', ');
        },
        // Stopped or failed half-way: nothing keeps spinning.
        interrupt() {
            all().filter((r) => r.running).forEach((r) => {
                r.running = false;
                r.row.classList.remove('is-running');
                r.row.classList.add('is-error');
                r.meta.textContent = t('interrupted');
            });
            settle();
        },
    };
}
