# Vendored front-end libraries

Copied verbatim from the npm tarballs (no CDN: the demo must work offline).
To upgrade, run `npm pack <pkg>@latest`, copy the file listed below and update
this note.

| File              | Package    | Version | Source path in tarball   | License                 |
|-------------------|------------|---------|--------------------------|-------------------------|
| `marked.esm.js`   | `marked`   | 18.0.13 | `lib/marked.esm.js`      | MIT (`LICENSE-marked.md`) |
| `purify.es.mjs`   | `dompurify`| 3.4.15  | `dist/purify.es.mjs`     | MPL-2.0 OR Apache-2.0 (`LICENSE-dompurify.txt`) |
| `barlow/*.woff2`   | `@fontsource/barlow` | 5.3.1 | `files/` (latin and latin-ext: 400, 500, 600; latin 400 italic) | OFL-1.1 (`LICENSE-barlow.txt`) |

`barlow/barlow.css` is written by hand from the package's CSS. `marked` and
`dompurify` are ES modules imported by `static/js/markdown.js`. Every Markdown string
rendered in the chat goes through `marked` and is then sanitized by `DOMPurify`
before touching the DOM.
