// Safe Markdown rendering: marked (GFM) → DOMPurify → DOM.
// Nothing coming from the model or the tools is ever assigned to innerHTML
// without passing through sanitize(); links open in a new tab with noopener.

import { marked } from '../vendor/marked.esm.js';
import DOMPurify from '../vendor/purify.es.mjs';

marked.use({ gfm: true, breaks: true, async: false });

DOMPurify.addHook('afterSanitizeAttributes', (node) => {
    if (node.tagName === 'A') {
        node.setAttribute('target', '_blank');
        node.setAttribute('rel', 'noopener noreferrer');
    }
});

const PURIFY_CONFIG = {
    USE_PROFILES: { html: true },
    FORBID_TAGS: ['style', 'script', 'iframe', 'form', 'input', 'button', 'object', 'embed', 'svg', 'math'],
    FORBID_ATTR: ['style', 'onerror', 'onload', 'srcset'],
    ALLOWED_URI_REGEXP: /^(?:https?|mailto):/i,
};

// Render a Markdown string into a sanitized DocumentFragment. Tables get a
// scrolling wrapper so wide results never break the layout.
export function renderMarkdown(text) {
    const html = marked.parse(String(text ?? ''));
    const clean = DOMPurify.sanitize(html, PURIFY_CONFIG);
    const tpl = document.createElement('template');
    tpl.innerHTML = clean;  // already sanitized
    tpl.content.querySelectorAll('table').forEach((table) => {
        const wrap = document.createElement('div');
        wrap.className = 'table-wrap';
        table.parentNode.insertBefore(wrap, table);
        wrap.appendChild(table);
    });
    return tpl.content;
}

export function setMarkdown(el, text) {
    el.replaceChildren(renderMarkdown(text));
}
