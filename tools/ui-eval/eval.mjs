// SkillMatch UI quality check + screenshot capture.
//
//   node eval.mjs            # uses http://localhost:5000
//   BASE_URL=... node eval.mjs
//
// It drives the app with Chromium to (a) capture the README screenshots into
// docs/screenshots/ and (b) assert the onboarding/help UX behaves: no console
// errors, first-visit hint shows once, the guide opens/closes (button, Esc,
// backdrop), focus is restored, an example prefills the input, and the layout
// renders at desktop and mobile widths.

import { chromium } from 'playwright';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';
import { mkdirSync } from 'node:fs';

const __dirname = dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = resolve(__dirname, '..', '..');
const SHOTS = resolve(REPO_ROOT, 'docs', 'screenshots');
const BASE_URL = process.env.BASE_URL || 'http://localhost:5000';

mkdirSync(SHOTS, { recursive: true });

let pass = 0, fail = 0;
const check = (name, cond) => {
  if (cond) { pass++; console.log(`  ✅ ${name}`); }
  else { fail++; console.log(`  ❌ ${name}`); }
};

const browser = await chromium.launch();

// ── Desktop pass ─────────────────────────────────────────────────────────────
const ctx = await browser.newContext({ viewport: { width: 1280, height: 850 } });
const page = await ctx.newPage();

const consoleErrors = [];
page.on('console', (m) => { if (m.type() === 'error') consoleErrors.push(m.text()); });
page.on('pageerror', (e) => consoleErrors.push(String(e)));

console.log(`\n▶ Loading ${BASE_URL}`);
await page.goto(BASE_URL, { waitUntil: 'networkidle' });
await page.waitForTimeout(400);

console.log('\n# First-visit onboarding');
const hint = page.locator('#onboard-hint');
check('one-time hint is visible on first visit', await hint.isVisible());
await page.screenshot({ path: resolve(SHOTS, '02-onboarding-hint.png') });

console.log('\n# Help guide modal');
await page.locator('#help-button').click();
const modal = page.locator('#help-modal');
check('guide opens from the ? button', await modal.isVisible());
check('opening the guide dismisses the hint', !(await hint.isVisible()));
const focusedIsDialog = await page.evaluate(() =>
  document.activeElement && document.activeElement.classList.contains('help-modal'));
check('focus moves into the dialog on open', focusedIsDialog);
check('guide shows the 6 capability cards', (await page.locator('.help-card').count()) === 6);
await page.waitForTimeout(350); // let the open animation settle before capturing
await page.screenshot({ path: resolve(SHOTS, '03-help-guide.png') });

// Esc closes + restores focus to the trigger.
await page.keyboard.press('Escape');
check('Esc closes the guide', !(await modal.isVisible()));
const focusBackOnButton = await page.evaluate(() => document.activeElement?.id === 'help-button');
check('focus returns to the ? button after close', focusBackOnButton);

// Backdrop click closes.
await page.locator('#help-button').click();
await page.mouse.click(8, 8); // top-left = on the overlay, outside the card
check('clicking the backdrop closes the guide', !(await modal.isVisible()));

// Example prefills the input and closes the guide.
await page.locator('#help-button').click();
await page.locator('.help-example').first().click();
const inputVal = await page.locator('#user-input').inputValue();
check('a guide example prefills the input', inputVal.length > 0);
check('using an example closes the guide', !(await modal.isVisible()));

console.log('\n# Model picker');
await page.locator('#combo-toggle').click();
check('model picker panel opens', await page.locator('#combo-panel').isVisible());
await page.waitForTimeout(300);
await page.screenshot({ path: resolve(SHOTS, '04-model-picker.png') });
await page.keyboard.press('Escape');

console.log('\n# Language switch');
await page.selectOption('#lang-picker', 'en');
await page.waitForTimeout(200);
const enTitle = await page.locator('#help-button').getAttribute('title');
check('help button title localizes to English', enTitle === 'Guide & tips');
await page.selectOption('#lang-picker', 'it');
await page.waitForTimeout(200);

console.log('\n# Clean home screenshot');
await page.locator('#onboard-hint-close').click().catch(() => {}); // ensure hint gone
await page.evaluate(() => window.scrollTo(0, 0));
await page.screenshot({ path: resolve(SHOTS, '01-home.png') });

console.log('\n# Hint does not return after dismissal');
await page.reload({ waitUntil: 'networkidle' });
await page.waitForTimeout(300);
check('hint stays hidden on a return visit', !(await page.locator('#onboard-hint').isVisible()));

check('no console errors during the session', consoleErrors.length === 0);
if (consoleErrors.length) consoleErrors.forEach((e) => console.log(`     · ${e}`));

await ctx.close();

// ── Mobile pass ──────────────────────────────────────────────────────────────
console.log('\n# Mobile layout (375px)');
const mctx = await browser.newContext({ viewport: { width: 375, height: 760 } });
const mpage = await mctx.newPage();
await mpage.goto(BASE_URL, { waitUntil: 'networkidle' });
await mpage.waitForTimeout(400);
await mpage.screenshot({ path: resolve(SHOTS, '05-home-mobile.png'), fullPage: true });
await mpage.locator('#help-button').click();
check('guide opens on mobile', await mpage.locator('#help-modal').isVisible());
await mpage.waitForTimeout(350);
await mpage.screenshot({ path: resolve(SHOTS, '06-help-mobile.png') });
await mctx.close();

await browser.close();

console.log(`\n──────────────\nResult: ${pass} passed, ${fail} failed`);
console.log(`Screenshots written to ${SHOTS}`);
process.exit(fail ? 1 : 0);
