// Site-wide settings: change the name here and it changes everywhere.
// The brand is two parts, shown stacked in the header: the product (the workshop) and the
// collection of ready-made models. `name` joins them for titles, og:site_name and the like.
// Translatable texts (tagline, description…) live in src/i18n/ui.ts.
const product = 'Custom Soul Container';
const collection = 'Gatonejos';

export const SITE = {
  product,
  collection,
  name: `${product} + ${collection}`,
  // Accent colour: the embed stripe in Discord and the mobile browser bar.
  themeColor: '#c49c47',
};

// Cloudflare Web Analytics site token for deadlock-catmod.pages.dev. Public: it ships in the HTML.
export const ANALYTICS_TOKEN = '622b1a0b08d140fb875061f026d0f298';
