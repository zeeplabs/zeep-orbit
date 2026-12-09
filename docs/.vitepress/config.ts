import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { defineConfig, type DefaultTheme, type HeadConfig } from 'vitepress';

// Where the site is served. `/` on Cloudflare; the GitHub Pages workflow sets
// DOCS_BASE=/zeep-orbit/ while Pages still hosts the site.
const BASE = process.env.DOCS_BASE ?? '/';
// Absolute origin, only used for canonical/hreflang tags and the sitemap. Left
// unset, those tags are skipped instead of pointing at a wrong host.
const SITE_URL = (process.env.DOCS_SITE_URL ?? '').replace(/\/$/, '');

const SITE_NAME = 'Zeep Orbit Docs';
const SITE_DESCRIPTION =
  'Zeep Orbit is a self-hosted platform that turns your data model into REST APIs and PostgreSQL schemas, with an AI frontend builder wired to that backend.';

const SOURCE_LOCALE = 'en';
const LOCALES = ['en', 'pt-BR'] as const;
type Locale = (typeof LOCALES)[number];

// Page title comes from the file's own frontmatter, so the sidebar never drifts
// from the page. Run `npm run generate:docs` first so pt-BR fallbacks exist.
function pageTitle(locale: Locale, slug: string): string {
  const file = [`${locale}/${slug}.md`, `${SOURCE_LOCALE}/${slug}.md`]
    .map((p) => resolve(__dirname, '..', p))
    .find(existsSync);
  const match = file && readFileSync(file, 'utf-8').match(/^title:\s*(.+)$/m);
  return match ? match[1].replace(/^["']|["']$/g, '') : slug;
}

// Pages that exist in a non-source locale only as an English copy (see
// scripts/generate-docs.ts): kept out of the sitemap, their canonical is the
// English URL.
function fallbackPaths(locale: Locale): Set<string> {
  const manifest = resolve(__dirname, '..', locale, '.gitignore');
  const listed = existsSync(manifest)
    ? readFileSync(manifest, 'utf-8')
        .split('\n')
        .filter((l) => l.endsWith('.md'))
        .map((l) => `${locale}/${l.replace(/\.md$/, '')}`.replace(/\/index$/, ''))
    : [];
  return new Set(listed);
}

function link(locale: Locale, slug: string): DefaultTheme.SidebarItem {
  const target = slug === 'index' ? `/${locale}/` : `/${locale}/${slug}`;
  return { text: pageTitle(locale, slug), link: target };
}

const GROUP_LABELS: Record<Locale, Record<string, string>> = {
  en: {
    start: 'Getting started',
    dashboard: 'Dashboard',
    builder: 'AI Frontend Builder',
    api: 'REST API',
    sdks: 'SDKs',
    licensing: 'Licensing',
  },
  'pt-BR': {
    start: 'Primeiros passos',
    dashboard: 'Painel',
    builder: 'Construtor de frontend com IA',
    api: 'API REST',
    sdks: 'SDKs',
    licensing: 'Licenciamento',
  },
};

function sidebar(locale: Locale): DefaultTheme.SidebarItem[] {
  const t = GROUP_LABELS[locale];
  return [
    {
      text: t.start,
      items: ['index', 'quickstart', 'configuration', 'deployment'].map((s) => link(locale, s)),
    },
    { text: t.dashboard, items: ['dashboard/overview', 'dashboard/apps'].map((s) => link(locale, s)) },
    { text: t.builder, items: [link(locale, 'ai-frontend-builder')] },
    { text: t.api, items: ['api/crud', 'api/files', 'api/rate-limiting'].map((s) => link(locale, s)) },
    { text: t.sdks, items: [link(locale, 'clients')] },
    { text: t.licensing, items: [link(locale, 'enterprise-licensing')] },
  ];
}

function nav(locale: Locale): DefaultTheme.NavItem[] {
  const p = `/${locale}`;
  const t = GROUP_LABELS[locale];
  return [
    { text: t.start, link: `${p}/quickstart`, activeMatch: `${p}/(quickstart|configuration|deployment)` },
    { text: t.builder, link: `${p}/ai-frontend-builder`, activeMatch: `${p}/ai-frontend-builder` },
    { text: t.api, link: `${p}/api/crud`, activeMatch: `${p}/api/` },
    { text: 'GitHub', link: 'https://github.com/zeeplabs/zeep-orbit' },
  ];
}

const ptBRTheme: DefaultTheme.Config = {
  nav: nav('pt-BR'),
  sidebar: { '/pt-BR/': sidebar('pt-BR') },
  outline: { label: 'Nesta página' },
  docFooter: { prev: 'Anterior', next: 'Próxima' },
  lastUpdated: { text: 'Atualizado em' },
  langMenuLabel: 'Idioma',
  returnToTopLabel: 'Voltar ao topo',
  sidebarMenuLabel: 'Menu',
  darkModeSwitchLabel: 'Aparência',
  lightModeSwitchTitle: 'Mudar para o tema claro',
  darkModeSwitchTitle: 'Mudar para o tema escuro',
  skipToContentLabel: 'Pular para o conteúdo',
};

export default defineConfig({
  base: BASE,
  title: SITE_NAME,
  titleTemplate: `:title | ${SITE_NAME}`,
  description: SITE_DESCRIPTION,
  cleanUrls: true,
  lastUpdated: true,
  // Internal notes (plans/specs) live next to the site but are not part of it.
  srcExclude: ['README.md', 'superpowers/**', 'node_modules/**'],
  sitemap: SITE_URL
    ? {
        hostname: SITE_URL,
        transformItems(items) {
          const fallbacks = new Set(
            LOCALES.filter((l) => l !== SOURCE_LOCALE).flatMap((l) => [...fallbackPaths(l)]),
          );
          return items.filter((item) => {
            const path = item.url.replace(/^\//, '').replace(/\/$/, '');
            // '' is the redirect page at the site root.
            return path !== '' && !fallbacks.has(path);
          });
        },
      }
    : undefined,
  head: [['link', { rel: 'icon', href: `${BASE}favicon.ico` }]],

  locales: {
    en: {
      label: 'English',
      lang: 'en',
      link: '/en/',
      themeConfig: { nav: nav('en'), sidebar: { '/en/': sidebar('en') } },
    },
    'pt-BR': {
      label: 'Português (Brasil)',
      lang: 'pt-BR',
      link: '/pt-BR/',
      themeConfig: ptBRTheme,
    },
  },

  themeConfig: {
    logo: { src: '/logo.svg', alt: 'Zeep Orbit' },
    socialLinks: [{ icon: 'github', link: 'https://github.com/zeeplabs/zeep-orbit' }],
    editLink: {
      pattern: 'https://github.com/zeeplabs/zeep-orbit/edit/develop/docs/:path',
      text: 'Edit this page on GitHub',
    },
    search: {
      provider: 'local',
      options: {
        locales: {
          'pt-BR': {
            translations: {
              button: { buttonText: 'Buscar', buttonAriaLabel: 'Buscar' },
              modal: {
                noResultsText: 'Nenhum resultado para',
                resetButtonTitle: 'Limpar busca',
                footer: { selectText: 'selecionar', navigateText: 'navegar', closeText: 'fechar' },
              },
            },
          },
        },
      },
    },
  },

  // The site root only redirects to /en/: it must not be indexed.
  // Canonical + hreflang need an absolute origin, so they are emitted only when
  // DOCS_SITE_URL is set. Pages that are only an English fallback in pt-BR point
  // their canonical at the English URL so they don't compete as duplicates.
  transformHead({ pageData }) {
    const rel = pageData.relativePath.replace(/\.md$/, '').replace(/(^|\/)index$/, '$1');
    if (rel === '') {
      return [
        ['meta', { name: 'robots', content: 'noindex' }],
        ['meta', { 'http-equiv': 'refresh', content: `0; url=${BASE}en/` }],
      ] satisfies HeadConfig[];
    }
    if (!SITE_URL) return [];

    const [locale, ...rest] = rel.split('/');
    if (!(LOCALES as readonly string[]).includes(locale)) return [];

    const path = rest.join('/');
    const url = (l: string) => `${SITE_URL}${BASE.replace(/\/$/, '')}/${l}/${path}`;
    const fallback = pageData.frontmatter.fallback === true;
    const title = pageData.frontmatter.title ?? SITE_NAME;
    const description = pageData.frontmatter.description ?? pageData.description ?? SITE_DESCRIPTION;

    return [
      ['link', { rel: 'canonical', href: fallback ? url(SOURCE_LOCALE) : url(locale) }],
      ...LOCALES.map((l): HeadConfig => ['link', { rel: 'alternate', hreflang: l, href: url(l) }]),
      ['link', { rel: 'alternate', hreflang: 'x-default', href: url(SOURCE_LOCALE) }],
      ['meta', { property: 'og:site_name', content: SITE_NAME }],
      ['meta', { property: 'og:type', content: 'website' }],
      ['meta', { property: 'og:title', content: title }],
      ['meta', { property: 'og:description', content: description }],
      ['meta', { property: 'og:url', content: url(locale) }],
      ['meta', { name: 'twitter:card', content: 'summary' }],
    ] satisfies HeadConfig[];
  },
});
