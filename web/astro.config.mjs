// @ts-check
import { defineConfig } from 'astro/config';
import { cspDirectives, scriptResources } from './csp.mjs';

// Static site (Cloudflare Pages / GitHub Pages). The API URL comes from PUBLIC_API_BASE.
// Spanish lives at / and English at /en/ (strings in src/i18n/ui.ts).
// Override `site` at build time with PUBLIC_SITE_URL for canonical, hreflang, and OpenGraph URLs.
// The CSP needs the API origin at build time; .env is read here as Astro reads it for the client.
try { process.loadEnvFile(); } catch { /* no .env: use the environment */ }
const env = process.env;

export default defineConfig({
  site: env.PUBLIC_SITE_URL || 'https://catmod.pages.dev',
  output: 'static',
  server: { port: 4321 }, // the API's default CORS origin is http://localhost:4321
  i18n: {
    defaultLocale: 'es',
    locales: ['es', 'en'],
    routing: { prefixDefaultLocale: false },
  },
  // A <meta> Content-Security-Policy on every page (see csp.mjs). Astro hashes its own scripts
  // and styles into script-src/style-src, so no 'unsafe-inline' is needed.
  security: {
    csp: {
      directives: cspDirectives(env.PUBLIC_API_BASE),
      scriptDirective: { resources: scriptResources },
    },
  },
});
