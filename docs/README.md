# docs (VitePress)

Public documentation site for Zeep Orbit, built with VitePress and served as a static site (`.vitepress/dist`).

## Layout

- `en/**.md` is the source of truth. Each locale lives in a folder (`en`, `pt-BR`) and every URL is locale-prefixed (`/en/...`, `/pt-BR/...`). `/` redirects to `/en/`.
- `pt-BR/` holds only translated pages. A page without a translation is generated as a copy of the English page by `scripts/generate-docs.ts` (frontmatter `fallback: true`, canonical points at the English URL). To translate a page, add the same path under `pt-BR/`; the generated copy is replaced on the next run. The copies are gitignored (`pt-BR/.gitignore` lists them).
- `.vitepress/config.ts` holds the sidebar, nav, locales and SEO tags. A new page must be added to the sidebar there; its label comes from the page's own `title` frontmatter.
- `public/_redirects` redirects the old Docusaurus URLs (`/docs/...`) on Cloudflare. GitHub Pages ignores it.
- `wrangler.jsonc` serves `.vitepress/dist` as Cloudflare Workers assets.
- `superpowers/` holds internal plans and specs. It is not part of the site (`srcExclude`).

## Commands

```bash
npm ci
npm run dev       # runs generate:docs first
npm run build     # runs generate:docs first; fails on dead internal links
npm run preview   # restart it after every build
```

## Environment

| Variable | Default | Effect |
| --- | --- | --- |
| `DOCS_BASE` | `/` | URL prefix the site is served under. The GitHub Pages workflow sets `/zeep-orbit/`. |
| `DOCS_SITE_URL` | unset | Absolute origin (no path). When set, the build adds canonical/hreflang/Open Graph tags and a sitemap. Unset, they are skipped rather than pointing at a wrong host. |

## Writing pages

- Markdown only, no MDX or JSX. A bare `{{ }}` or `<tag>` outside a code span or fence is parsed by Vue and breaks the build: put it in backticks or a fence.
- Admonitions use `::: info`, `::: tip`, `::: warning` and `::: danger`, closed by `:::`.
- Internal links are absolute and locale-prefixed (`/en/quickstart`). A folder index is linked with a trailing slash (`/en/`).
- Code fences need a language Shiki knows (`dotenv`, not `env`).
- Every page starts with `title:` frontmatter and one `#` heading with the same text.
