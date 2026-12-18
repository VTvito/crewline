// Crewline UI quality check + README screenshot capture.
//
//   node eval.mjs --mock     # starts mock-server.mjs on a free port (no backend needed)
//   node eval.mjs --mock --lang it   # Italian screenshots into docs/screenshots/it/
//   node eval.mjs            # uses BASE_URL or http://localhost:5000 (real stack)
//   BASE_URL=... node eval.mjs
//
// It drives the app with Chromium to (a) capture the README screenshots into
// docs/screenshots/ and (b) assert the UX: onboarding hint + help guide, model
// picker, language switch, a streamed answer (steps, Markdown table, timeline,
// metrics, context), the gate that holds a write (focus, confirm, cancel, failed
// write, receipt after a reload), Stop during streaming, the "/" palette, dark mode persistence, mobile drawers,
// no console errors and no horizontal scroll at 375px.
//
// The chat/HITL checks need the scripted mock backend (deterministic answers,
// no LLM cost); against a real stack they are skipped unless FULL=1.

import { chromium } from 'playwright';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';
import { mkdirSync } from 'node:fs';

const __dirname = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(__dirname, '..', '..');
// Screenshot language: English by default (docs/screenshots), --lang it for the
// Italian set used by README.it.md (docs/screenshots/it).
const langArg = process.argv.includes('--lang') ? process.argv[process.argv.indexOf('--lang') + 1] : process.env.SHOT_LANG;
const LANG = langArg === 'it' ? 'it' : 'en';
const SHOTS = LANG === 'it' ? resolve(REPO_ROOT, 'docs', 'screenshots', 'it') : resolve(REPO_ROOT, 'docs', 'screenshots');
const LOCALE = { locale: LANG === 'it' ? 'it-IT' : 'en-US', timezoneId: 'Europe/Rome' };
const PROMPTS = LANG === 'it'
    ? { search: 'Trova consulenti con competenze Azure e Kubernetes', write: 'Apri una richiesta di staffing per un Kubernetes Engineer sul primo ingaggio' }
    : { search: 'Find consultants with Azure and Kubernetes skills', write: 'Open a Kubernetes Engineer staffing request for the first engagement' };
const pinLang = (c) => c.addInitScript((l) => { try { if (!localStorage.getItem('crewline.language')) localStorage.setItem('crewline.language', l); } catch { /* ignore */ } }, LANG);
const USE_MOCK = process.argv.includes('--mock');

let mock = null;
let BASE_URL = process.env.BASE_URL || 'http://localhost:5000';
if (USE_MOCK) {
    const { startMockServer } = await import('./mock-server.mjs');
    mock = await startMockServer(0, '127.0.0.1', { lang: LANG });
    BASE_URL = mock.url;
}
const RUN_CHAT = USE_MOCK || process.env.FULL === '1';

mkdirSync(SHOTS, { recursive: true });

let pass = 0, fail = 0;
const check = (name, cond) => {
    if (cond) { pass++; console.log(`  ✅ ${name}`); }
    else { fail++; console.log(`  ❌ ${name}`); }
};
const shot = (page, name, opts = {}) => page.screenshot({ path: resolve(SHOTS, `${name}.png`), ...opts });

// Everything is served locally: a request to another host is a regression.
function trackErrors(page, sink) {
    const origin = new URL(BASE_URL).origin;
    page.on('request', (r) => { if (/^https?:/.test(r.url()) && !r.url().startsWith(origin)) sink.push(`third-party request: ${r.url()}`); });
    page.on('console', (m) => {
        if (m.type() !== 'error') return;
        sink.push(m.text());
    });
    page.on('pageerror', (e) => sink.push(String(e)));
}

async function noHorizontalScroll(page) {
    return page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1
        && document.body.scrollWidth <= window.innerWidth + 1);
}

async function visibleSoon(locator, timeout = 5000) {
    try { await locator.first().waitFor({ state: 'visible', timeout }); return true; } catch { return false; }
}

const browser = await chromium.launch();

try {
    // ── Desktop pass ─────────────────────────────────────────────────────────
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 850 }, colorScheme: 'light', ...LOCALE });
    await pinLang(ctx);
    const page = await ctx.newPage();
    const consoleErrors = [];
    trackErrors(page, consoleErrors);

    console.log(`\n▶ Loading ${BASE_URL}${USE_MOCK ? ' (mock backend)' : ''}`);
    await page.goto(BASE_URL, { waitUntil: 'networkidle' });
    await page.waitForTimeout(400);

    console.log('\n# Shell');
    check('page title is Crewline', (await page.title()).startsWith('Crewline'));
    check('empty state shows 3 example prompts, the last one a write', (await page.locator('#chat-container .example-btn').count()) === 3
        && (await page.locator('#chat-container .start.is-write').count()) === 1);
    check('conversations sidebar is visible', await page.locator('#conv-sidebar').isVisible());
    check('agent panel is visible', await page.locator('#agent-panel').isVisible());
    check('empty agent sections are hidden behind one explanation', await page.locator('#agent-intro').isVisible()
        && (await page.locator('.ap-section:visible').count()) === 0);
    check('the local font is loaded', await page.evaluate(() => document.fonts.check('16px Barlow')));

    console.log('\n# First-visit onboarding');
    const hint = page.locator('#onboard-hint');
    check('one-time hint is visible on first visit', await hint.isVisible());
    await shot(page, '02-onboarding-hint');

    console.log('\n# Help guide modal');
    await page.locator('#help-button').click();
    const modal = page.locator('#help-modal');
    check('guide opens from the ? button', await modal.isVisible());
    check('opening the guide dismisses the hint', !(await hint.isVisible()));
    const focusInDialog = await page.evaluate(() => {
        const d = document.getElementById('help-modal');
        return !!(document.activeElement && d.contains(document.activeElement));
    });
    check('focus moves into the dialog on open', focusInDialog);
    check('guide shows the 6 capability cards', (await page.locator('.help-card').count()) === 6);
    await page.waitForTimeout(350); // let the open animation settle before capturing
    await shot(page, '03-help-guide');

    await page.keyboard.press('Escape');
    check('Esc closes the guide', !(await modal.isVisible()));
    check('focus returns to the ? button after close', await page.evaluate(() => document.activeElement?.id === 'help-button'));

    await page.locator('#help-button').click();
    await page.mouse.click(8, 8); // on the ::backdrop, outside the card
    await page.waitForTimeout(100);
    check('clicking the backdrop closes the guide', !(await modal.isVisible()));

    await page.locator('#help-button').click();
    await page.locator('.help-example').first().click();
    check('a guide example prefills the input', (await page.locator('#user-input').inputValue()).length > 0);
    check('using an example closes the guide', !(await modal.isVisible()));
    await page.locator('#user-input').fill('');

    console.log('\n# Model picker');
    await page.locator('#combo-toggle').click();
    check('model picker panel opens', await page.locator('#combo-panel').isVisible());
    await page.waitForTimeout(400);
    if (USE_MOCK) {
        check('picker lists the 3 mock models', (await page.locator('#combo-list .combo-item').count()) === 3);
        check('free model is tagged FREE', (await page.locator('#combo-list .ci-free').count()) === 1);
        check('availability legend is shown (OpenRouter)', await page.locator('#combo-legend').isVisible());
    }
    await shot(page, '04-model-picker');
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Escape');
    check('Esc closes the model picker', !(await page.locator('#combo-panel').isVisible()));

    console.log('\n# Language switch');
    await page.selectOption('#lang-picker', 'it');
    await page.waitForTimeout(200);
    check('document language switches to Italian', (await page.evaluate(() => document.documentElement.lang)) === 'it');
    await page.selectOption('#lang-picker', 'en');
    await page.waitForTimeout(200);
    check('help button title localizes to English', (await page.locator('#help-button').getAttribute('title')) === 'Guide & tips');
    check('empty state localizes to English', (await page.locator('.empty-title').textContent()) === 'See how an agent works, and where it stops');
    await page.selectOption('#lang-picker', LANG);
    await page.waitForTimeout(200);

    console.log('\n# Clean home screenshot');
    await page.locator('#onboard-hint-close').click().catch(() => {});
    await shot(page, '01-home');
    check('no horizontal scroll on desktop', await noHorizontalScroll(page));

    console.log('\n# Command palette');
    await page.locator('#user-input').focus();
    await page.keyboard.type('/');
    check('typing "/" opens the command palette', await visibleSoon(page.locator('#cmd-palette'), 1500));
    check('palette offers /compact', ((await page.locator('#cmd-palette').textContent()) || '').includes('/compact'));
    await page.keyboard.press('Escape');
    check('Esc closes the palette', !(await page.locator('#cmd-palette').isVisible()));
    await page.locator('#user-input').fill('');

    if (RUN_CHAT) {
        console.log('\n# Streamed answer');
        const input = page.locator('#user-input');
        await input.fill(PROMPTS.search);
        await input.press('Enter');
        check('Stop button appears during streaming', await visibleSoon(page.locator('#stop-button'), 1500));
        check('send button shows the busy state', await page.locator('#send-button.busy').count() === 1);
        check('the running tool is shown as a step', await visibleSoon(page.locator('.steps.is-live .step.is-running code', { hasText: 'search_consultants' }), 2500));
        check('answer finishes with follow-up chips', await visibleSoon(page.locator('.followups .chip'), 10000));
        check('Stop button hidden after the answer', !(await page.locator('#stop-button').isVisible()));
        check('user bubble rendered', (await page.locator('.message.user .bubble').count()) === 1);
        check('markdown table rendered in a scroll wrapper', (await page.locator('.message.assistant .md .table-wrap table tbody tr').count()) === 3);
        check('markdown bold rendered', (await page.locator('.message.assistant .md strong').count()) > 0);
        check('steps fold into a summary above the answer', (await page.locator('.steps:not([open]):not(.is-live)').count()) === 1 && (await page.locator('.step').count()) === 1);
        await page.locator('.steps-summary').click();
        check('the summary opens the steps', await visibleSoon(page.locator('.step code', { hasText: 'search_consultants' }), 1000));
        check('copy and regenerate actions shown', (await page.locator('.copy-btn').count()) >= 1 && (await page.locator('.regen-btn').count()) === 1);
        check('agent timeline has a completed tool entry', (await page.locator('#timeline .tl-entry .tl-status.ok').count()) >= 1);
        check('one timeline entry per tool call (legacy events not duplicated)', (await page.locator('#timeline .tl-turn').last().locator('.tl-entry').count()) === 1);
        check('timeline entry shows item count', ((await page.locator('#timeline .tl-entry .tl-meta').first().textContent()) || '').includes('3'));
        const metricsText = ((await page.locator('#metrics-view').textContent()) || '').replace(/[.,\s  ]/g, '');
        check('agent intro gives way to the sections', !(await page.locator('#agent-intro').isVisible()));
        check('metrics are shown (tokens + model)', await page.locator('#metrics-view').isVisible()
            && metricsText.includes('3396') && metricsText.includes('openai/gpt-4o-mini'));
        check('session context populated', await visibleSoon(page.locator('#context-view .ctx-block'), 3000));
        check('conversation appears (active) in the sidebar', await visibleSoon(page.locator('.conv-item.active'), 3000));

        console.log('\n# Human-in-the-loop confirmation');
        await input.fill(PROMPTS.write);
        await input.press('Enter');
        const gate = page.locator('.message.assistant .gate').last();
        const gateIs = (st) => visibleSoon(page.locator(`.message.assistant:has(.gate) .gate[data-state="${st}"]`).last(), 6000);
        check('the gate appears in the chat, waiting', await gateIs('waiting'));
        check('gate lists the arguments with readable labels', (await gate.locator('.gate-field').count()) >= 5
            && !((await gate.locator('.gate-fields').textContent()) || '').includes('_'));
        check('gate can show the exact call', ((await gate.locator('.gate-call pre').textContent()) || '').includes('engagement_reference'));
        check('focus is on the card, not on Confirm', await page.evaluate(() => document.activeElement?.classList.contains('gate')));
        await page.keyboard.press('Enter');
        await page.waitForTimeout(300);
        check('a stray Enter does not confirm the write', (await gate.getAttribute('data-state')) === 'waiting');
        check('timeline shows the action awaiting confirmation', (await page.locator('#timeline .tl-entry.is-confirm').count()) >= 1);
        await shot(page, '07-agent-panel-hitl');
        await gate.locator('.gate-confirm').click();
        check('confirmed outcome appears in the chat', await visibleSoon(page.locator('.message.assistant .md', { hasText: 'SR-2026-016' }), 5000));
        check('timeline marks the action confirmed', await visibleSoon(page.locator('#timeline .tl-entry[data-entry-id^="confirm-"] .tl-status.ok'), 3000));
        check('audit list shows the confirmed write', await visibleSoon(page.locator('#audit-list .audit-item .tag-ok'), 3000));
        check('the gate stays as a receipt with the record id', await gateIs('recorded') && ((await gate.textContent()) || '').includes('SR-2026-016'));
        check('a decided gate has no buttons left', (await gate.locator('button').count()) === 0);

        console.log('\n# Cancelled and failed writes');
        await input.fill(PROMPTS.write);
        await input.press('Enter');
        await visibleSoon(page.locator('.gate[data-state="waiting"]'), 6000);
        await gate.locator('.gate-cancel').click();
        check('cancelling leaves a receipt that says so', await gateIs('cancelled'));
        // A confirmed write can fail: the server says so in function_calls[].error.
        await page.route('**/chat/confirm', (r) => r.fulfill({ json: {
            response: 'The write failed.', confirmed: true, audit_id: 9, usage: null,
            function_calls: [{ function: 'create_staffing_request', arguments: {}, error: 'staffing-api is unavailable' }],
        } }));
        await input.fill(PROMPTS.write);
        await input.press('Enter');
        await visibleSoon(page.locator('.gate[data-state="waiting"]'), 6000);
        await gate.locator('.gate-confirm').click();
        check('a failed write is not shown as recorded', await gateIs('failed') && ((await gate.textContent()) || '').includes('staffing-api is unavailable'));
        await page.unroute('**/chat/confirm');

        console.log('\n# Stop');
        await input.fill(PROMPTS.search);
        await input.press('Enter');
        await visibleSoon(page.locator('#stop-button'), 1500);
        await page.waitForTimeout(300);
        await page.locator('#stop-button').click();
        check('stopping marks the answer interrupted', await visibleSoon(page.locator('.bubble-interrupted'), 3000));
        check('Stop button hidden after abort', !(await page.locator('#stop-button').isVisible()));
        check('input is usable again after abort', await page.locator('#send-button').isEnabled());
    }

    console.log('\n# Dark mode');
    await page.locator('#theme-toggle').click();
    check('theme toggle switches to dark', (await page.evaluate(() => document.documentElement.getAttribute('data-theme'))) === 'dark');
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    check('dark theme persists across reload', (await page.evaluate(() => document.documentElement.getAttribute('data-theme'))) === 'dark');
    const bg = await page.evaluate(() => getComputedStyle(document.body).backgroundColor);
    check('dark background applied', bg === 'rgb(21, 38, 30)');
    if (RUN_CHAT) {
        check('reload reopens the active conversation', (await page.locator('.message').count()) > 0);
        const names = await page.locator('#timeline .tl-name').allTextContents();
        check('timeline rebuilt from the trace (5 turns, no unnamed entries)',
            (await page.locator('#timeline .tl-turn').count()) === 5 && names.length > 0 && !names.includes('?'));
        check('timeline replays the three proposed writes', (await page.locator('#timeline .tl-entry[data-entry-id^="confirm-"]').count()) === 3);
        // The third decision never reached the mock, so that write is still open.
        const states = await page.locator('.gate').evaluateAll((gs) => gs.map((g) => g.dataset.state));
        check('receipts and the open gate are back after a reload', states.join() === 'recorded,cancelled,waiting');
        check('the replayed receipt has the record id', ((await page.locator('.gate').first().locator('.gate-record').textContent()) || '') === 'SR-2026-016');
    }
    if (RUN_CHAT) {
        check('a cancelled write is not listed as an error', !((await page.locator('#timeline').textContent()) || '').includes(LANG === 'it' ? 'errore' : 'error'));
        await page.locator('.gate').first().evaluate((n) => n.scrollIntoView({ block: 'center' }));
        await page.waitForTimeout(200);
    }
    await shot(page, '08-dark-mode');
    await page.locator('#theme-toggle').click();

    console.log('\n# Hint does not return after dismissal');
    check('hint stays hidden on a return visit', !(await page.locator('#onboard-hint').isVisible()));

    check('no console errors during the desktop session', consoleErrors.length === 0);
    consoleErrors.forEach((e) => console.log(`     · ${e}`));
    await ctx.close();

    // ── Mobile pass ──────────────────────────────────────────────────────────
    console.log('\n# Mobile layout (375px)');
    const mctx = await browser.newContext({ viewport: { width: 375, height: 760 }, colorScheme: 'light', isMobile: true, hasTouch: true, ...LOCALE });
    await pinLang(mctx);
    const mpage = await mctx.newPage();
    const mErrors = [];
    trackErrors(mpage, mErrors);
    await mpage.goto(BASE_URL, { waitUntil: 'networkidle' });
    await mpage.waitForTimeout(400);
    await mpage.locator('#onboard-hint-close').click().catch(() => {});
    check('no horizontal scroll at 375px', await noHorizontalScroll(mpage));
    check('side panels start closed on mobile', !(await mpage.locator('#conv-sidebar.open').count()) && !(await mpage.locator('#agent-panel.open').count()));
    await shot(mpage, '05-home-mobile');

    await mpage.locator('#toggle-conv').click();
    await mpage.waitForTimeout(300);
    check('conversations drawer opens', (await mpage.locator('#conv-sidebar.open').count()) === 1 && await mpage.locator('#conv-sidebar').isVisible());
    check('drawer backdrop shown', await mpage.locator('#drawer-backdrop').isVisible());
    await mpage.locator('#drawer-backdrop').click({ position: { x: 360, y: 400 } });
    await mpage.waitForTimeout(300);
    check('backdrop click closes the drawer', (await mpage.locator('#conv-sidebar.open').count()) === 0);

    await mpage.locator('#toggle-agent').click();
    await mpage.waitForTimeout(300);
    check('agent drawer opens', (await mpage.locator('#agent-panel.open').count()) === 1);
    await mpage.locator('#agent-panel .panel-close').click();
    await mpage.waitForTimeout(300);
    check('agent drawer closes from its close button', (await mpage.locator('#agent-panel.open').count()) === 0);
    check('still no horizontal scroll after drawers', await noHorizontalScroll(mpage));

    if (RUN_CHAT) {
        await mpage.locator('.start.is-write .example-btn').click();
        check('the write example reaches the gate on mobile', await visibleSoon(mpage.locator('.gate[data-state="waiting"]'), 6000));
        await mpage.waitForTimeout(400);
        check('the gate opens from its top, inside the chat', await mpage.evaluate(() =>
            document.querySelector('.gate').getBoundingClientRect().top >= document.getElementById('chat-scroll').getBoundingClientRect().top));
        check('no horizontal scroll with the gate', await noHorizontalScroll(mpage));
    }

    await mpage.locator('#help-button').click();
    check('guide opens on mobile', await mpage.locator('#help-modal').isVisible());
    await mpage.waitForTimeout(350);
    await shot(mpage, '06-help-mobile');
    await mpage.keyboard.press('Escape');

    check('no console errors during the mobile session', mErrors.length === 0);
    mErrors.forEach((e) => console.log(`     · ${e}`));
    await mctx.close();
} catch (e) {
    fail++;
    console.log(`  ❌ unexpected failure: ${e && e.stack ? e.stack : e}`);
} finally {
    await browser.close();
    if (mock) mock.server.close();
}

console.log(`\n──────────────\nResult: ${pass} passed, ${fail} failed`);
console.log(`Screenshots written to ${SHOTS}`);
process.exit(fail ? 1 : 0);
